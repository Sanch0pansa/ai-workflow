package app

import (
	"context"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

type GateOutput struct {
	Port     identity.PortName
	Artifact artifact.Artifact
}

type GateRequest struct {
	RunID        identity.WorkflowRunID
	StageID      identity.StageID
	AttemptID    identity.StageAttemptID
	WaveID       identity.GateWaveID
	CheckID      identity.GateCheckID
	Gate         workflow.Gate
	Outputs      []GateOutput
	Workspace    Workspace
	Continuation string
}

type GateExecution struct {
	Status       run.GateStatus
	Content      string
	Continuation string
}

type GateExecutor interface {
	Execute(context.Context, GateRequest) (GateExecution, error)
}

type GateArtifactReader interface {
	ReadGateArtifact(context.Context, artifact.Artifact) ([]byte, error)
}
