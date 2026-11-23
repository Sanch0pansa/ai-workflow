package app

import (
	"context"
	"errors"

	"ai-workflow/internal/domain/run"
)

// ErrStageWaiting leaves the current attempt open for the next invocation.
var ErrStageWaiting = errors.New("stage is waiting for input")

// ErrStageInterrupted leaves the attempt open when its execution cannot be safely finalized.
var ErrStageInterrupted = errors.New("stage execution was interrupted")

type StageExecutionStatus string

const (
	StageExecutionCompleted   StageExecutionStatus = "completed"
	StageExecutionWaiting     StageExecutionStatus = "waiting"
	StageExecutionCancelled   StageExecutionStatus = "cancelled"
	StageExecutionInterrupted StageExecutionStatus = "interrupted"
	StageExecutionFailed      StageExecutionStatus = "failed"
)

// StageExecutionResult distinguishes resumable outcomes from failure and completion.
// Err preserves the cause for every outcome other than completion.
type StageExecutionResult struct {
	Status StageExecutionStatus
	Err    error
}

// StageExecutor executes an attempt in a prepared workspace. The service owns
// workspace preparation, output collection and changes to the workflow run.
type StageExecutor interface {
	Execute(context.Context, run.StageAttempt, Workspace, MaterializedInputs) StageExecutionResult
}
