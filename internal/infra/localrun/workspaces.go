package localrun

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

	"ai-workflow/internal/domain/run"
)

type workspaceDescriptor struct {
	Directory string `json:"directory"`
	Baseline  string `json:"baseline,omitempty"`
	Type      string `json:"type"`
	Device    uint64 `json:"device"`
	Inode     uint64 `json:"inode"`
}

func (e *StageExecutor) workspace(attempt run.StageAttempt) (workspaceDescriptor, error) {
	descriptorPath := filepath.Join(e.Store.dir, "workspaces", string(attempt.ID)+".json")
	data, err := os.ReadFile(descriptorPath)
	if err == nil {
		var descriptor workspaceDescriptor
		if err := json.Unmarshal(data, &descriptor); err != nil {
			return descriptor, err
		}
		return descriptor, validateWorkspace(descriptor)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return workspaceDescriptor{}, err
	}
	if attempt.PreviousAttemptID != "" {
		previous, err := os.ReadFile(filepath.Join(e.Store.dir, "workspaces", string(attempt.PreviousAttemptID)+".json"))
		if err != nil {
			return workspaceDescriptor{}, fmt.Errorf("restore previous workspace: %w", err)
		}
		var descriptor workspaceDescriptor
		if err := json.Unmarshal(previous, &descriptor); err != nil {
			return descriptor, err
		}
		if err := validateWorkspace(descriptor); err != nil {
			return descriptor, err
		}
		descriptor.Baseline = ""
		return e.saveWorkspace(descriptorPath, descriptor, attempt)
	}
	spec := attempt.Definition.Workspace
	kind := string(spec.Type)
	if kind == "" {
		kind = "legacy"
	}
	var dir string
	err = nil
	switch kind {
	case "legacy":
		dir = filepath.Join(e.Store.dir, "attempts", string(attempt.ID))
		if err := os.MkdirAll(dir, 0700); err != nil {
			return workspaceDescriptor{}, err
		}
	case "existing":
		dir, err = e.resolveBinding(spec.Path)
	case "temporary", "git_worktree":
		var root string
		root, err = e.resolveBinding(spec.Path)
		if err != nil {
			break
		}
		var name string
		_, runID := e.Store.IDs()
		name, err = workspaceName(spec.Template, string(runID), string(attempt.Definition.ID), string(attempt.ID))
		if err != nil {
			break
		}
		dir = filepath.Join(root, name)
		var repo string
		if kind == "git_worktree" {
			repo, err = e.resolveBinding(spec.Repository)
			if err != nil {
				break
			}
		}
		var recovered *workspaceDescriptor
		recovered, err = e.prepareOwnedWorkspace(descriptorPath, root, name, kind, repo, attemptRequiresDiff(attempt))
		if err == nil && recovered != nil {
			return e.saveWorkspace(descriptorPath, *recovered, attempt)
		}

	default:
		return workspaceDescriptor{}, fmt.Errorf("unknown workspace type %q", kind)
	}
	if err != nil {
		return workspaceDescriptor{}, fmt.Errorf("prepare %s workspace: %w", kind, err)
	}
	descriptor := workspaceDescriptor{Directory: dir, Type: kind}
	info, err := os.Stat(dir)
	if err != nil {
		return descriptor, err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		descriptor.Device, descriptor.Inode = uint64(stat.Dev), stat.Ino
	}
	if err := validateWorkspace(descriptor); err != nil {
		return descriptor, err
	}
	return e.saveWorkspace(descriptorPath, descriptor, attempt)
}

func (e *StageExecutor) saveWorkspace(path string, descriptor workspaceDescriptor, attempt run.StageAttempt) (workspaceDescriptor, error) {
	for _, specID := range attempt.Definition.Outputs {
		if attempt.ArtifactSpecs[specID].Type == "diff" && descriptor.Baseline == "" {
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
func (e *StageExecutor) resolveBinding(name string) (string, error) {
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
	Directory  string               `json:"directory"`
	Type       string               `json:"type"`
	Repository string               `json:"repository,omitempty"`
	Token      string               `json:"token"`
	Descriptor *workspaceDescriptor `json:"descriptor,omitempty"`
}

// prepareOwnedWorkspace records intent before creation and proves ownership on recovery.
func (e *StageExecutor) prepareOwnedWorkspace(descriptorPath, root, name, kind, repo string, requiresDiff bool) (*workspaceDescriptor, error) {
	dir := filepath.Join(root, name)
	intentPath := descriptorPath + ".intent"
	if err := os.MkdirAll(filepath.Dir(intentPath), 0700); err != nil {
		return nil, err
	}
	intent := workspaceIntent{Directory: dir, Type: kind, Repository: repo}
	data, err := os.ReadFile(intentPath)
	if err == nil {
		if err := json.Unmarshal(data, &intent); err != nil {
			return nil, fmt.Errorf("read workspace intent: %w", err)
		}
		if intent.Directory != dir || intent.Type != kind || intent.Repository != repo || intent.Token == "" {
			return nil, errors.New("workspace intent does not match requested workspace")
		}
		if _, err := os.Lstat(dir); err == nil {
			owner, err := os.ReadFile(filepath.Join(dir, workspaceOwnerFile))
			if err != nil || string(owner) != intent.Token {
				return nil, fmt.Errorf("workspace %q exists without matching ownership marker", dir)
			}
			if intent.Descriptor != nil {
				if err := validateWorkspace(*intent.Descriptor); err != nil {
					return nil, err
				}
				return intent.Descriptor, nil
			}
			if requiresDiff {
				return nil, fmt.Errorf("workspace %q was created but its baseline was not saved; cannot restore it safely", dir)
			}
			return nil, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if _, err := os.Lstat(dir); err == nil {
			return nil, fmt.Errorf("workspace %q already exists", dir)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		var token [32]byte
		if _, err := rand.Read(token[:]); err != nil {
			return nil, err
		}
		intent.Token = hex.EncodeToString(token[:])
		if err := writeWorkspaceIntent(intentPath, intent, true); err != nil {
			return nil, err
		}
	} else {
		return nil, err
	}
	rootDir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer rootDir.Close()
	if parent := filepath.Dir(name); parent != "." {
		if err := rootDir.MkdirAll(parent, 0700); err != nil {
			return nil, err
		}
	}
	if kind == "temporary" {
		err = rootDir.Mkdir(name, 0700)
	} else {
		err = runGit(repo, "worktree", "add", "--detach", "--", dir, "HEAD")
	}
	if err != nil {
		return nil, err
	}
	marker, err := rootDir.OpenFile(filepath.Join(name, workspaceOwnerFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	_, writeErr := marker.WriteString(intent.Token)
	syncErr := marker.Sync()
	if err := errors.Join(writeErr, syncErr, marker.Close()); err != nil {
		return nil, err
	}
	return nil, syncDirectory(dir)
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
		if attempt.ArtifactSpecs[specID].Type == "diff" {
			return true
		}
	}
	return false
}
