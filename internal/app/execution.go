package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"ai-workflow/internal/agent"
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
	preparedExecutor  PreparedStageExecutor
}

func NewExecuteCurrentStage(
	declarationStore DeclarationStore,
	runStore RunStore,
	stageExecutor StageExecutor,
	gateExecutors map[workflow.GateType]GateExecutor,
) *StagesExecutionService {
	return &StagesExecutionService{
		declarationStore: declarationStore,
		runStore:         runStore,
		stageExecutor:    stageExecutor,
		gateExecutors:    gateExecutors,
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
			if err := e.executeAttempt(ctx, w, r, attempt); err != nil {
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
		stage := r.StageRuns[id]
		if stage.Status != run.StageStatusRunning {
			continue
		}
		for _, attempt := range stage.Attempts {
			if attempt.ID == stage.CurrentAttemptID && attempt.Status == run.AttemptStatusRunning {
				return attempt.Snapshot(), true
			}
		}
	}
	return run.StageAttempt{}, false
}

func (e *StagesExecutionService) executeStage(ctx context.Context, w *workflow.Workflow, r *run.WorkflowRun, stageID identity.StageID) error {
	if e.stageExecutor == nil {
		return errors.New("stage executor is not configured")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	attempt, err := e.initializeAttempt(w, r, stageID)
	if err != nil {
		return err
	}
	return e.executeAttempt(ctx, w, r, attempt)
}

func (e *StagesExecutionService) executeAttempt(ctx context.Context, w *workflow.Workflow, r *run.WorkflowRun, attempt run.StageAttempt) error {
	if e.stageExecutor == nil {
		return errors.New("stage executor is not configured")
	}
	outputs, executeErr := e.executeStageWork(ctx, attempt)
	if errors.Is(executeErr, agent.ErrSessionPersistence) {
		return executeErr
	}
	if errors.Is(executeErr, ErrStageWaiting) || (ctx.Err() != nil && errors.Is(executeErr, ctx.Err())) {
		return executeErr
	}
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

// executeStageWork keeps preparation and collection in the application scenario.
func (e *StagesExecutionService) executeStageWork(ctx context.Context, attempt run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
	if e.workspaceManager == nil && e.artifactWorkspace == nil && e.preparedExecutor == nil {
		return e.stageExecutor.Execute(ctx, attempt)
	}
	if e.workspaceManager == nil || e.artifactWorkspace == nil || e.preparedExecutor == nil {
		return nil, errors.New("workspace, artifact and prepared executor ports must all be configured")
	}
	workspace, err := e.workspaceManager.PrepareWorkspace(ctx, attempt)
	if err != nil {
		return nil, fmt.Errorf("prepare workspace: %w", err)
	}
	inputs, err := e.artifactWorkspace.MaterializeInputs(ctx, attempt, workspace)
	if err != nil {
		return nil, fmt.Errorf("materialize inputs: %w", err)
	}
	if err := e.preparedExecutor.ExecutePrepared(ctx, attempt, workspace); err != nil {
		return nil, err
	}
	outputs, err := e.artifactWorkspace.CollectOutputs(ctx, attempt, workspace, inputs)
	if err != nil {
		return nil, fmt.Errorf("collect outputs: %w", err)
	}
	return outputs, nil
}
