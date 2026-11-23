package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

type StagesExecutionService struct {
	declarationStore  DeclarationStore
	runStore          RunStore
	stageExecutor     StageExecutor
	gateExecutors     map[workflow.GateType]GateExecutor
	workspaceManager  WorkspaceManager
	artifactWorkspace ArtifactWorkspace
}

func NewExecuteCurrentStage(
	declarationStore DeclarationStore,
	runStore RunStore,
	workspaceManager WorkspaceManager,
	artifactWorkspace ArtifactWorkspace,
	stageExecutor StageExecutor,
	gateExecutors map[workflow.GateType]GateExecutor,
) *StagesExecutionService {
	return &StagesExecutionService{
		declarationStore: declarationStore, runStore: runStore,
		workspaceManager: workspaceManager, artifactWorkspace: artifactWorkspace,
		stageExecutor: stageExecutor, gateExecutors: gateExecutors,
	}
}

func (e *StagesExecutionService) Execute(ctx context.Context, workflowID identity.WorkflowID, runID identity.WorkflowRunID) error {
	w, err := e.declarationStore.ReadDeclaration(workflowID)
	if err != nil {
		return err
	}
	r, err := e.runStore.ReadRun(runID)
	if err != nil {
		return err
	}
	if r.WorkflowID != workflowID {
		return fmt.Errorf("run %q belongs to workflow %q, not %q", runID, r.WorkflowID, workflowID)
	}
	stageIDs, err := r.ReadyStages(w)
	if err != nil {
		return err
	}
	if err := e.runStore.SaveRun(r); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if attempt, ok := currentCheckingAttempt(w, r); ok {
			if err := e.executeGates(ctx, w, r, attempt); err != nil {
				return fmt.Errorf("stage %q: %w", attempt.Definition.ID, err)
			}
		} else if attempt, ok := currentRunningAttempt(w, r); ok {
			if err := e.executeStage(ctx, w, r, attempt.Definition.ID); err != nil {
				return fmt.Errorf("stage %q: %w", attempt.Definition.ID, err)
			}
		} else {
			if len(stageIDs) == 0 {
				return nil
			}
			slices.Sort(stageIDs)
			stageID := stageIDs[0]
			if err := e.executeStage(ctx, w, r, stageID); err != nil {
				return fmt.Errorf("stage %q: %w", stageID, err)
			}
		}
		stageIDs, err = r.ReadyStages(w)
		if err != nil {
			return err
		}
	}
}

func currentRunningAttempt(w *workflow.Workflow, r *run.WorkflowRun) (run.StageAttempt, bool) {
	if r.Status == run.RunStatusCompleted {
		return run.StageAttempt{}, false
	}
	for _, id := range w.RequiredStageIDs() {
		if attempt, ok := runningStageAttempt(r.StageRuns[id]); ok {
			return attempt, true
		}
	}
	return run.StageAttempt{}, false
}

func runningStageAttempt(stage *run.StageRun) (run.StageAttempt, bool) {
	if stage == nil || stage.Status != run.StageStatusRunning {
		return run.StageAttempt{}, false
	}
	for _, attempt := range stage.Attempts {
		if attempt.ID == stage.CurrentAttemptID && attempt.Status == run.AttemptStatusRunning {
			return attempt.Snapshot(), true
		}
	}
	return run.StageAttempt{}, false
}

func (e *StagesExecutionService) executeStage(ctx context.Context, w *workflow.Workflow, r *run.WorkflowRun, stageID identity.StageID) error {
	if e.stageExecutor == nil || e.workspaceManager == nil || e.artifactWorkspace == nil {
		return errors.New("workspace, artifact and stage executor ports must all be configured")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	attempt, ok := runningStageAttempt(r.StageRuns[stageID])
	if !ok {
		var err error
		attempt, err = e.initializeAttempt(w, r, stageID)
		if err != nil {
			return err
		}
	}
	outputs, result := e.executeAttempt(ctx, attempt)
	if result.Status == StageExecutionWaiting || result.Status == StageExecutionCancelled || result.Status == StageExecutionInterrupted {
		return result.Err
	}
	executeErr := result.Err
	return e.handleAttemptResult(w, r, attempt.Definition.ID, attempt.ID, outputs, executeErr)
}

func (e *StagesExecutionService) initializeAttempt(w *workflow.Workflow, r *run.WorkflowRun, stageID identity.StageID) (run.StageAttempt, error) {
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return run.StageAttempt{}, fmt.Errorf("generate attempt ID: %w", err)
	}
	attempt, err := r.StartAttempt(w, stageID, identity.StageAttemptID(hex.EncodeToString(idBytes[:])))
	if err != nil {
		return run.StageAttempt{}, err
	}
	if err := e.runStore.SaveRun(r); err != nil {
		return run.StageAttempt{}, err
	}
	return attempt, nil
}

func (e *StagesExecutionService) handleAttemptResult(
	w *workflow.Workflow,
	r *run.WorkflowRun,
	stageID identity.StageID,
	attemptID identity.StageAttemptID,
	outputs map[identity.PortName]artifact.Artifact,
	executeErr error,
) error {
	if executeErr == nil {
		executeErr = r.SubmitOutputs(w, stageID, attemptID, outputs)
	}
	if executeErr != nil {
		if err := r.FailAttempt(w, stageID, attemptID, executeErr.Error()); err != nil {
			return errors.Join(executeErr, fmt.Errorf("record attempt failure: %w", err))
		}
	}
	if err := e.runStore.SaveRun(r); err != nil {
		return errors.Join(executeErr, fmt.Errorf("save run: %w", err))
	}
	return executeErr
}

// executeAttempt coordinates workspace preparation, execution and output collection.
func (e *StagesExecutionService) executeAttempt(ctx context.Context, attempt run.StageAttempt) (map[identity.PortName]artifact.Artifact, StageExecutionResult) {
	workspace, err := e.workspaceManager.PrepareWorkspace(ctx, attempt)
	if err != nil {
		return nil, executionError(ctx, fmt.Errorf("prepare workspace: %w", err))
	}
	inputs, err := e.artifactWorkspace.MaterializeInputs(ctx, attempt, workspace)
	if err != nil {
		return nil, executionError(ctx, fmt.Errorf("materialize inputs: %w", err))
	}
	result := e.stageExecutor.Execute(ctx, attempt, workspace, inputs)
	switch result.Status {
	case StageExecutionCompleted:
		if result.Err != nil {
			return nil, executionFailure(fmt.Errorf("completed stage returned an error: %w", result.Err))
		}
	case StageExecutionWaiting:
		return nil, StageExecutionResult{Status: StageExecutionWaiting, Err: errors.Join(ErrStageWaiting, result.Err)}
	case StageExecutionInterrupted:
		if result.Err == nil {
			return nil, executionFailure(errors.New("interrupted stage returned no cause"))
		}
		return nil, StageExecutionResult{Status: result.Status, Err: errors.Join(ErrStageInterrupted, result.Err)}
	case StageExecutionCancelled, StageExecutionFailed:
		if result.Err == nil {
			return nil, executionFailure(fmt.Errorf("stage returned %q without a cause", result.Status))
		}
		return nil, result
	default:
		return nil, executionFailure(fmt.Errorf("invalid stage execution status %q", result.Status))
	}
	outputs, err := e.artifactWorkspace.CollectOutputs(ctx, attempt, workspace, inputs)
	if err != nil {
		return nil, executionError(ctx, fmt.Errorf("collect outputs: %w", err))
	}
	return outputs, result
}

func executionFailure(err error) StageExecutionResult {
	return StageExecutionResult{Status: StageExecutionFailed, Err: err}
}

func executionError(ctx context.Context, err error) StageExecutionResult {
	if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
		return StageExecutionResult{Status: StageExecutionCancelled, Err: err}
	}
	return executionFailure(err)
}
