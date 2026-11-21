package app

import (
	"context"
	"errors"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
)

// ErrStageWaiting leaves the current attempt open for the next invocation.
var ErrStageWaiting = errors.New("stage is waiting for input")

// StageExecutor executes an attempt and returns its output artifacts by port.
// The attempt is a snapshot; the caller coordinates changes to the workflow run.
// The same attempt is passed again after ErrStageWaiting or context cancellation.
type StageExecutor interface {
	Execute(ctx context.Context, attempt run.StageAttempt) (map[identity.PortName]artifact.Artifact, error)
}
