package app

import (
	"context"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

// Workspace identifies the local workspace and its stable baseline.
type Workspace struct {
	Directory string
	Baseline  string
	Kind      workflow.WorkspaceType
	Identity  string
}

// MaterializedInputs describes the files placed in a workspace for an attempt.
type MaterializedInputs struct {
	ManifestPath    string
	Inputs          map[identity.PortName]string
	PreviousOutputs map[identity.PortName]string
	Outputs         map[identity.PortName]string
	GateResults     []run.GateResult
}

type WorkspaceManager interface {
	PrepareWorkspace(context.Context, run.StageAttempt) (Workspace, error)
}

type ArtifactWorkspace interface {
	MaterializeInputs(context.Context, run.StageAttempt, Workspace) (MaterializedInputs, error)
	CollectOutputs(context.Context, run.StageAttempt, Workspace, MaterializedInputs) (map[identity.PortName]artifact.Artifact, error)
}
