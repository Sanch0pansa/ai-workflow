package workspace

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

type workspaceDescriptor struct {
	Directory string                 `json:"directory"`
	Baseline  string                 `json:"baseline,omitempty"`
	Type      workflow.WorkspaceType `json:"type"`
	Device    uint64                 `json:"device"`
	Inode     uint64                 `json:"inode"`
}

func (e *LocalFileWorkspaceManager) workspace(attempt run.StageAttempt) (workspaceDescriptor, error) {
	descriptorPath := e.workspaceDescriptorPath(attempt.ID)
	descriptor, err := readWorkspaceDescriptor(descriptorPath)
	if err == nil {
		return descriptor, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return workspaceDescriptor{}, err
	}

	if attempt.PreviousAttemptID != "" {
		descriptor, err = readWorkspaceDescriptor(e.workspaceDescriptorPath(attempt.PreviousAttemptID))
		if err != nil {
			return workspaceDescriptor{}, fmt.Errorf("restore previous workspace: %w", err)
		}
		descriptor.Baseline = ""
	} else {
		descriptor, err = e.createWorkspace(descriptorPath, attempt)
		if err != nil {
			return workspaceDescriptor{}, err
		}
	}
	return e.saveWorkspace(descriptorPath, descriptor, attempt)
}

func (e *LocalFileWorkspaceManager) workspaceDescriptorPath(attemptID identity.StageAttemptID) string {
	return filepath.Join(e.Store.Directory(), "workspaces", string(attemptID)+".json")
}

func readWorkspaceDescriptor(path string) (workspaceDescriptor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return workspaceDescriptor{}, err
	}
	var descriptor workspaceDescriptor
	if err := json.Unmarshal(data, &descriptor); err != nil {
		return descriptor, err
	}
	return descriptor, validateWorkspace(descriptor)
}

func (e *LocalFileWorkspaceManager) createWorkspace(descriptorPath string, attempt run.StageAttempt) (workspaceDescriptor, error) {
	spec := attempt.Definition.Workspace
	var dir string
	var recovered *workspaceDescriptor
	var err error
	switch spec.Type {
	case workflow.WorkspaceAttemptDirectory:
		dir = filepath.Join(e.Store.Directory(), "attempts", string(attempt.ID))
		err = os.MkdirAll(dir, 0700)
	case workflow.WorkspaceExisting:
		dir, err = e.resolveBinding(spec.Path)
	case workflow.WorkspaceTemporary, workflow.WorkspaceGitWorktree:
		dir, recovered, err = e.createOwnedWorkspace(descriptorPath, attempt)
	default:
		return workspaceDescriptor{}, fmt.Errorf("unknown workspace type %q", spec.Type)
	}
	if err != nil {
		return workspaceDescriptor{}, fmt.Errorf("prepare %s workspace: %w", spec.Type, err)
	}
	if recovered != nil {
		return *recovered, nil
	}
	return describeWorkspace(dir, spec.Type)
}

func (e *LocalFileWorkspaceManager) createOwnedWorkspace(descriptorPath string, attempt run.StageAttempt) (string, *workspaceDescriptor, error) {
	spec := attempt.Definition.Workspace
	root, err := e.resolveBinding(spec.Path)
	if err != nil {
		return "", nil, err
	}
	_, runID := e.Store.IDs()
	name, err := workspaceName(spec.Template, string(runID), string(attempt.Definition.ID), string(attempt.ID))
	if err != nil {
		return "", nil, err
	}
	var repo string
	if spec.Type == workflow.WorkspaceGitWorktree {
		repo, err = e.resolveBinding(spec.Repository)
		if err != nil {
			return "", nil, err
		}
	}
	descriptor, err := e.prepareOwnedWorkspace(descriptorPath, root, name, spec.Type, repo, attemptRequiresDiff(attempt))
	return filepath.Join(root, name), descriptor, err
}

func describeWorkspace(dir string, kind workflow.WorkspaceType) (workspaceDescriptor, error) {
	descriptor := workspaceDescriptor{Directory: dir, Type: kind}
	info, err := os.Stat(dir)
	if err != nil {
		return descriptor, err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		descriptor.Device, descriptor.Inode = uint64(stat.Dev), stat.Ino
	}
	return descriptor, validateWorkspace(descriptor)
}

func (e *LocalFileWorkspaceManager) saveWorkspace(path string, descriptor workspaceDescriptor, attempt run.StageAttempt) (workspaceDescriptor, error) {
	for _, specID := range attempt.Definition.Outputs {
		if attempt.ArtifactSpecs[specID].Type == artifact.ArtifactTypeDiff && descriptor.Baseline == "" {
			output, err := exec.Command("git", "-C", descriptor.Directory, "rev-parse", "--verify", "HEAD^{commit}").Output()
			if err != nil {
				return descriptor, fmt.Errorf("workspace baseline HEAD: %w", err)
			}
			descriptor.Baseline = strings.TrimSpace(string(output))
			break
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return descriptor, err
	}
	if err := saveWorkspaceIntentDescriptor(path, descriptor); err != nil {
		return descriptor, err
	}
	data, err := json.Marshal(descriptor)
	if err != nil {
		return descriptor, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".workspace-*.tmp")
	if err != nil {
		return descriptor, err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	closeErr := file.Close()
	if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
		return descriptor, err
	}
	if err := os.Link(file.Name(), path); err != nil {
		return descriptor, err
	}
	return descriptor, nil
}

func validateWorkspace(d workspaceDescriptor) error {
	info, err := os.Stat(d.Directory)
	if err != nil {
		return fmt.Errorf("restore workspace %q: %w", d.Directory, err)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && d.Inode != 0 && (d.Device != uint64(stat.Dev) || d.Inode != stat.Ino) {
		return fmt.Errorf("workspace %q identity changed", d.Directory)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace %q is not a directory", d.Directory)
	}
	if d.Baseline != "" {
		if err := runGit(d.Directory, "cat-file", "-e", d.Baseline+"^{commit}"); err != nil {
			return fmt.Errorf("workspace baseline: %w", err)
		}
	}
	return nil
}
func (e *LocalFileWorkspaceManager) resolveBinding(name string) (string, error) {
	value, ok := e.Bindings[name]
	if !ok || value == "" {
		return "", fmt.Errorf("missing workspace binding %q", name)
	}
	path, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	return path, nil
}
func workspaceName(template, runID, stageID, attemptID string) (string, error) {
	if template == "" {
		template = "{attempt_id}"
	}
	for _, v := range []string{runID, stageID, attemptID} {
		if v == "" || v == "." || v == ".." || strings.ContainsAny(v, `/\\`) {
			return "", errors.New("unsafe workspace identifier")
		}
	}
	name := strings.NewReplacer("{run_id}", runID, "{stage_id}", stageID, "{attempt_id}", attemptID).Replace(template)
	if name == "" || !filepath.IsLocal(name) || strings.ContainsAny(name, `\\{}`) {
		return "", fmt.Errorf("unsafe workspace template %q", template)
	}
	return name, nil
}
func runGit(dir string, args ...string) error {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

const workspaceOwnerFile = ".ai-workflow-workspace-owner"

type workspaceIntent struct {
	Directory  string                 `json:"directory"`
	Type       workflow.WorkspaceType `json:"type"`
	Repository string                 `json:"repository,omitempty"`
	Token      string                 `json:"token"`
	Descriptor *workspaceDescriptor   `json:"descriptor,omitempty"`
}

// prepareOwnedWorkspace records intent before creation and proves ownership on recovery.
func (e *LocalFileWorkspaceManager) prepareOwnedWorkspace(descriptorPath, root, name string, kind workflow.WorkspaceType, repo string, requiresDiff bool) (*workspaceDescriptor, error) {
	intentPath := descriptorPath + ".intent"
	if err := os.MkdirAll(filepath.Dir(intentPath), 0700); err != nil {
		return nil, err
	}
	requested := workspaceIntent{Directory: filepath.Join(root, name), Type: kind, Repository: repo}
	intent, existing, err := loadOrCreateWorkspaceIntent(intentPath, requested)
	if err != nil {
		return nil, err
	}
	if existing {
		descriptor, found, err := recoverOwnedWorkspace(intent, requiresDiff)
		if err != nil || found {
			return descriptor, err
		}
	}
	return nil, createOwnedWorkspaceDirectory(root, name, intent)
}

func loadOrCreateWorkspaceIntent(path string, requested workspaceIntent) (workspaceIntent, bool, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		var intent workspaceIntent
		if err := json.Unmarshal(data, &intent); err != nil {
			return intent, false, fmt.Errorf("read workspace intent: %w", err)
		}
		if intent.Directory != requested.Directory || intent.Type != requested.Type || intent.Repository != requested.Repository || intent.Token == "" {
			return intent, false, errors.New("workspace intent does not match requested workspace")
		}
		return intent, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return requested, false, err
	}
	if _, err := os.Lstat(requested.Directory); err == nil {
		return requested, false, fmt.Errorf("workspace %q already exists", requested.Directory)
	} else if !errors.Is(err, os.ErrNotExist) {
		return requested, false, err
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return requested, false, err
	}
	requested.Token = hex.EncodeToString(token[:])
	if err := writeWorkspaceIntent(path, requested, true); err != nil {
		return requested, false, err
	}
	return requested, false, nil
}

func recoverOwnedWorkspace(intent workspaceIntent, requiresDiff bool) (*workspaceDescriptor, bool, error) {
	if _, err := os.Lstat(intent.Directory); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	owner, err := os.ReadFile(filepath.Join(intent.Directory, workspaceOwnerFile))
	if err != nil || string(owner) != intent.Token {
		return nil, true, fmt.Errorf("workspace %q exists without matching ownership marker", intent.Directory)
	}
	if intent.Descriptor != nil {
		return intent.Descriptor, true, validateWorkspace(*intent.Descriptor)
	}
	if requiresDiff {
		return nil, true, fmt.Errorf("workspace %q was created but its baseline was not saved; cannot restore it safely", intent.Directory)
	}
	return nil, true, nil
}

func createOwnedWorkspaceDirectory(root, name string, intent workspaceIntent) error {
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer rootDir.Close()
	if parent := filepath.Dir(name); parent != "." {
		if err := rootDir.MkdirAll(parent, 0700); err != nil {
			return err
		}
	}
	switch intent.Type {
	case workflow.WorkspaceTemporary:
		err = rootDir.Mkdir(name, 0700)
	case workflow.WorkspaceGitWorktree:
		err = runGit(intent.Repository, "worktree", "add", "--detach", "--", intent.Directory, "HEAD")
	default:
		return fmt.Errorf("unsupported owned workspace type %q", intent.Type)
	}
	if err != nil {
		return err
	}
	return writeWorkspaceOwner(rootDir, name, intent)
}

func writeWorkspaceOwner(rootDir *os.Root, name string, intent workspaceIntent) error {
	marker, err := rootDir.OpenFile(filepath.Join(name, workspaceOwnerFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := marker.WriteString(intent.Token)
	syncErr := marker.Sync()
	if err := errors.Join(writeErr, syncErr, marker.Close()); err != nil {
		return err
	}
	return syncDirectory(intent.Directory)
}

func saveWorkspaceIntentDescriptor(descriptorPath string, descriptor workspaceDescriptor) error {
	path := descriptorPath + ".intent"
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var intent workspaceIntent
	if err := json.Unmarshal(data, &intent); err != nil {
		return err
	}
	if intent.Directory != descriptor.Directory || intent.Type != descriptor.Type {
		return errors.New("workspace intent does not match descriptor")
	}
	intent.Descriptor = &descriptor
	return writeWorkspaceIntent(path, intent, false)
}

func writeWorkspaceIntent(path string, intent workspaceIntent, exclusive bool) error {
	data, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".workspace-intent-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(data)
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if exclusive {
		err = os.Link(file.Name(), path)
	} else {
		err = os.Rename(file.Name(), path)
	}
	if err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}

func attemptRequiresDiff(attempt run.StageAttempt) bool {
	for _, specID := range attempt.Definition.Outputs {
		if attempt.ArtifactSpecs[specID].Type == artifact.ArtifactTypeDiff {
			return true
		}
	}
	return false
}
