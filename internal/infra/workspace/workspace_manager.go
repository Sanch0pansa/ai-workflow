package workspace

import (
	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
)

type workspaceStore interface {
	Directory() string
	IDs() (identity.WorkflowID, identity.WorkflowRunID)
	ReadArtifact(identity.ArtifactID) (*artifact.Artifact, error)
	ReadRun(identity.WorkflowRunID) (*run.WorkflowRun, error)
}

// LocalFileWorkspaceManager implements workspace preparation and artifact materialization.
type LocalFileWorkspaceManager struct {
	Store    workspaceStore
	Bindings map[string]string
}

var (
	_ app.WorkspaceManager  = (*LocalFileWorkspaceManager)(nil)
	_ app.ArtifactWorkspace = (*LocalFileWorkspaceManager)(nil)
)
