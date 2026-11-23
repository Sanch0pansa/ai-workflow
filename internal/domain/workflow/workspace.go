package workflow

import (
	"fmt"
	"path/filepath"
	"strings"
)

type WorkspaceType string

const (
	WorkspaceAttemptDirectory WorkspaceType = ""
	WorkspaceExisting         WorkspaceType = "existing"
	WorkspaceTemporary        WorkspaceType = "temporary"
	WorkspaceGitWorktree      WorkspaceType = "git_worktree"
)

// WorkspaceSpec names runtime bindings rather than embedding machine-specific paths.
// An empty type selects a local directory dedicated to the attempt.
type WorkspaceSpec struct {
	Type       WorkspaceType `json:"type,omitempty" yaml:"type,omitempty"`
	Path       string        `json:"path,omitempty" yaml:"path,omitempty"`
	Repository string        `json:"repository,omitempty" yaml:"repository,omitempty"`
	Template   string        `json:"template,omitempty" yaml:"template,omitempty"`
}

func (s WorkspaceSpec) validate() error {
	switch s.Type {
	case WorkspaceAttemptDirectory:
		if s.Path != "" || s.Repository != "" || s.Template != "" {
			return fmt.Errorf("workspace fields require a type")
		}
	case WorkspaceExisting:
		if s.Path == "" || s.Repository != "" || s.Template != "" {
			return fmt.Errorf("existing workspace requires path and forbids repository and template")
		}
	case WorkspaceTemporary:
		if s.Path == "" || s.Repository != "" {
			return fmt.Errorf("temporary workspace requires path and forbids repository")
		}
	case WorkspaceGitWorktree:
		if s.Path == "" || s.Repository == "" {
			return fmt.Errorf("git_worktree requires path and repository")
		}
	default:
		return fmt.Errorf("unknown workspace type %q", s.Type)
	}
	return nil
}

func validateRelativePath(path string) error {
	if path == "" || filepath.IsAbs(path) || !filepath.IsLocal(path) || strings.ContainsRune(path, '\\') {
		return fmt.Errorf("path %q must be a local relative path", path)
	}
	return nil
}
