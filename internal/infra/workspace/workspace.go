package workspace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/infra/idgen"
)

type manifest struct {
	ManifestPath    string                       `json:"-"`
	Inputs          map[identity.PortName]string `json:"inputs"`
	PreviousOutputs map[identity.PortName]string `json:"previous_outputs"`
	Outputs         map[identity.PortName]string `json:"outputs"`
	GateResults     []run.GateResult             `json:"gate_results,omitempty"`
}

func prepareWorkspace(dir string, attempt run.StageAttempt, store workspaceStore) (manifest, error) {
	paths := manifest{
		Inputs:          make(map[identity.PortName]string, len(attempt.Inputs)),
		PreviousOutputs: make(map[identity.PortName]string, len(attempt.PreviousOutputs)),
		Outputs:         make(map[identity.PortName]string, len(attempt.Definition.Outputs)),
	}
	inputDir, err := attemptInputDirectory(attempt)
	if err != nil {
		return paths, err
	}
	paths.ManifestPath = filepath.Join(inputDir, "manifest.json")
	root, err := os.OpenRoot(dir)
	if err != nil {
		return paths, err
	}
	defer root.Close()
	attemptID := string(attempt.ID)
	restored, found, err := restoreMaterializedInputs(store, root, dir, attemptID, paths.ManifestPath)
	if err != nil {
		return paths, err
	}
	if found {
		return restored, nil
	}
	if err := materializeAttemptInputs(root, inputDir, attempt, store, &paths); err != nil {
		return paths, err
	}
	if err := writeManifest(root, paths); err != nil {
		return paths, err
	}
	if err := saveMaterializedInputs(store, root, dir, attemptID, paths.ManifestPath, paths); err != nil {
		return paths, err
	}
	return paths, nil
}

func attemptInputDirectory(attempt run.StageAttempt) (string, error) {
	inputDir := attempt.Definition.InputDir
	if inputDir == "" {
		inputDir = ".stage_input"
	}
	if !filepath.IsLocal(inputDir) {
		return "", fmt.Errorf("invalid input directory %q", inputDir)
	}
	attemptID := string(attempt.ID)
	if attemptID == "" || attemptID == "." || attemptID == ".." || strings.ContainsAny(attemptID, `/\`) {
		return "", fmt.Errorf("invalid attempt ID %q", attemptID)
	}
	return filepath.Join(inputDir, attemptID), nil
}

func materializeAttemptInputs(root *os.Root, inputDir string, attempt run.StageAttempt, store workspaceStore, paths *manifest) error {
	gateResults, err := readFeedbackGateResults(store, attempt.Feedback.GateResults)
	if err != nil {
		return err
	}
	paths.GateResults = gateResults
	for _, folder := range []string{filepath.Join(inputDir, "inputs"), filepath.Join(inputDir, "previous"), "outputs"} {
		if err := root.MkdirAll(folder, 0700); err != nil {
			return err
		}
	}
	if err := materialize(root, filepath.Join(inputDir, "inputs"), attempt.Inputs, attempt, store, paths.Inputs); err != nil {
		return err
	}
	if err := materialize(root, filepath.Join(inputDir, "previous"), attempt.PreviousOutputs, attempt, store, paths.PreviousOutputs); err != nil {
		return err
	}
	for port, specID := range attempt.Definition.Outputs {
		paths.Outputs[port] = artifactPath("outputs", port, attempt.ArtifactSpecs[specID].Type)
		if configured := attempt.Definition.OutputPaths[port]; configured != "" {
			paths.Outputs[port] = configured
		}
	}
	return nil
}

func writeManifest(root *os.Root, paths manifest) error {
	data, err := json.MarshalIndent(paths, "", "  ")
	if err != nil {
		return err
	}
	return writeInput(root, paths.ManifestPath, data)
}

func materialize(
	root *os.Root, folder string, ports map[identity.PortName]identity.ArtifactID,
	attempt run.StageAttempt, store workspaceStore, paths map[identity.PortName]string,
) error {
	for port, id := range ports {
		a, err := store.ReadArtifact(id)
		if err != nil {
			return err
		}
		path := artifactPath(folder, port, attempt.ArtifactSpecs[a.ArtifactSpecID].Type)
		data := []byte(a.Content)
		if a.Diff != nil {
			if err := validateDiffWorkspace(*a.Diff); err != nil {
				return fmt.Errorf("read diff artifact %q: %w", id, err)
			}
			cmd := exec.Command("git", "-C", a.Diff.Workspace, "diff", "--binary", a.Diff.BaselineCommit, "--")
			data, err = cmd.Output()
			if err != nil {
				return fmt.Errorf("read diff artifact %q: %w", id, err)
			}
			if err := validateDiffWorkspace(*a.Diff); err != nil {
				return fmt.Errorf("read diff artifact %q: %w", id, err)
			}
		}
		if err := writeInput(root, path, data); err != nil {
			return err
		}
		paths[port] = path
	}
	return nil
}

func writeInput(root *os.Root, path string, data []byte) error {
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(err) {
		existing, readErr := root.ReadFile(path)
		if readErr == nil && bytes.Equal(existing, data) {
			return nil
		}
		return fmt.Errorf("input path %q already exists", path)
	}
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	return errors.Join(writeErr, file.Close())
}

func artifactPath(folder string, port identity.PortName, kind artifact.ArtifactType) string {
	return filepath.Join(folder, url.PathEscape(string(port))+"."+string(kind))
}

func collectOutputs(dir string, attempt run.StageAttempt, paths manifest, baseline string) (map[identity.PortName]artifact.Artifact, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()

	outputs := make(map[identity.PortName]artifact.Artifact, len(paths.Outputs))
	for port, path := range paths.Outputs {
		specID := attempt.Definition.Outputs[port]
		if attempt.ArtifactSpecs[specID].Type == artifact.ArtifactTypeDiff {
			workspaceIdentity, err := identifyDiffWorkspace(dir)
			if err != nil {
				return nil, fmt.Errorf("output %q: %w", port, err)
			}
			outputs[port] = artifact.Artifact{ID: identity.ArtifactID(idgen.NewID()), ArtifactSpecID: specID, Diff: &artifact.DiffReference{Workspace: dir, BaselineCommit: baseline, Identity: workspaceIdentity}}
			continue
		}
		if configured := attempt.Definition.OutputPaths[port]; configured != "" {
			path = configured
		}
		if !filepath.IsLocal(path) {
			return nil, fmt.Errorf("output %q: invalid path %q", port, path)
		}
		matches, err := filepath.Glob(filepath.Join(dir, path))
		if err != nil || len(matches) == 0 {
			return nil, fmt.Errorf("output %q: no matching file for %q", port, path)
		}
		path, err = filepath.Rel(dir, matches[0])
		if err != nil || !filepath.IsLocal(path) {
			return nil, fmt.Errorf("output %q: invalid path", port)
		}
		info, err := root.Lstat(path)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", port, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("output %q is not a regular file", port)
		}
		if info.Size() > artifact.MaxContentBytes {
			return nil, fmt.Errorf("output %q exceeds maximum size of %d bytes", port, artifact.MaxContentBytes)
		}
		data, err := root.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("output %q: %w", port, err)
		}
		if attempt.ArtifactSpecs[specID].Type == artifact.ArtifactTypeJSON && !json.Valid(data) {
			return nil, fmt.Errorf("output %q is not valid JSON", port)
		}
		outputs[port] = artifact.Artifact{
			ID: identity.ArtifactID(idgen.NewID()), ArtifactSpecID: specID, Content: string(data),
		}
	}
	return outputs, nil
}

func readFeedbackGateResults(store workspaceStore, refs []run.GateResultRef) ([]run.GateResult, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if store == nil {
		return nil, errors.New("feedback gate results require a run store")
	}
	_, runID := store.IDs()
	savedRun, err := store.ReadRun(runID)
	if err != nil {
		return nil, err
	}
	results := make([]run.GateResult, 0, len(refs))
	for _, ref := range refs {
		result, ok := findFeedbackGateResult(savedRun, ref)
		if !ok {
			return nil, fmt.Errorf("feedback gate result %q in stage %q attempt %q not found", ref.ResultID, ref.StageID, ref.AttemptID)
		}
		results = append(results, result)
	}
	return results, nil
}

func findFeedbackGateResult(savedRun *run.WorkflowRun, ref run.GateResultRef) (run.GateResult, bool) {
	stage := savedRun.StageRuns[ref.StageID]
	if stage != nil {
		for _, attempt := range stage.Attempts {
			if attempt.ID != ref.AttemptID {
				continue
			}
			for _, result := range attempt.GateResults {
				if result.ID == ref.ResultID {
					return result, true
				}
			}
		}
	}
	return run.GateResult{}, false
}

// materializedInputs records the first successful materialization so that a
// mutable diff source is not read again when the same attempt resumes.
type materializedInputs struct {
	Directory string            `json:"directory"`
	Paths     manifest          `json:"paths"`
	Hashes    map[string]string `json:"hashes"`
}

func restoreMaterializedInputs(store workspaceStore, root *os.Root, dir, attemptID, manifestPath string) (manifest, bool, error) {
	if store == nil || store.Directory() == "" {
		return manifest{}, false, nil
	}
	data, err := os.ReadFile(filepath.Join(store.Directory(), "materialized", attemptID+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return manifest{}, false, nil
	}
	if err != nil {
		return manifest{}, false, err
	}
	var saved materializedInputs
	if err := json.Unmarshal(data, &saved); err != nil {
		return manifest{}, false, fmt.Errorf("read materialized inputs: %w", err)
	}
	if saved.Directory != dir || len(saved.Hashes) == 0 {
		return manifest{}, false, errors.New("materialized inputs do not match workspace")
	}
	if _, exists := saved.Hashes[manifestPath]; !exists {
		return manifest{}, false, errors.New("materialized manifest does not match attempt")
	}
	for path, expected := range saved.Hashes {
		hash, err := hashInput(root, path)
		if err != nil {
			return manifest{}, false, fmt.Errorf("restore input %q: %w", path, err)
		}
		if hash != expected {
			return manifest{}, false, fmt.Errorf("materialized input %q was changed", path)
		}
	}
	saved.Paths.ManifestPath = manifestPath
	return saved.Paths, true, nil
}

func saveMaterializedInputs(store workspaceStore, root *os.Root, dir, attemptID, manifestPath string, paths manifest) error {
	if store == nil || store.Directory() == "" {
		return nil
	}
	saved := materializedInputs{Directory: dir, Paths: paths, Hashes: make(map[string]string)}
	inputPaths := []string{manifestPath}
	for _, path := range paths.Inputs {
		inputPaths = append(inputPaths, path)
	}
	for _, path := range paths.PreviousOutputs {
		inputPaths = append(inputPaths, path)
	}
	for _, path := range inputPaths {
		hash, err := hashInput(root, path)
		if err != nil {
			return err
		}
		saved.Hashes[path] = hash
	}
	data, err := json.Marshal(saved)
	if err != nil {
		return err
	}
	folder := filepath.Join(store.Directory(), "materialized")
	if err := os.MkdirAll(folder, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(folder, ".inputs-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if err := os.Link(file.Name(), filepath.Join(folder, attemptID+".json")); err != nil {
		return err
	}
	return syncDirectory(folder)
}

func hashInput(root *os.Root, path string) (string, error) {
	if !filepath.IsLocal(path) {
		return "", fmt.Errorf("invalid input path")
	}
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("input is not a regular file")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func identifyDiffWorkspace(dir string) (artifact.WorkspaceIdentity, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return artifact.WorkspaceIdentity{}, fmt.Errorf("inspect diff workspace %q: %w", dir, err)
	}
	if !info.IsDir() {
		return artifact.WorkspaceIdentity{}, fmt.Errorf("diff workspace %q is not a directory", dir)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Ino == 0 {
		return artifact.WorkspaceIdentity{}, errors.New("workspace identity is unavailable")
	}
	return artifact.WorkspaceIdentity{Device: uint64(stat.Dev), Inode: stat.Ino}, nil
}

func validateDiffWorkspace(ref artifact.DiffReference) error {
	if ref.Identity.Inode == 0 {
		return errors.New("diff workspace identity is missing")
	}
	identity, err := identifyDiffWorkspace(ref.Workspace)
	if err != nil {
		return err
	}
	if identity != ref.Identity {
		return fmt.Errorf("diff workspace %q identity changed", ref.Workspace)
	}
	return nil
}
