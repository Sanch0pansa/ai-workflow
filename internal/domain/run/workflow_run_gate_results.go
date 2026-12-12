package run

import (
	"fmt"
	"reflect"

	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/workflow"
)

func (r *WorkflowRun) RecordGateResult(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, result GateResult) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	_, attempt, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	for _, existing := range attempt.GateResults {
		if existing.ID == result.ID {
			if reflect.DeepEqual(existing, result) {
				return nil
			}
			return fmt.Errorf("gate result ID %q conflicts with existing result", result.ID)
		}
	}
	if err := attempt.validateGateResult(result); err != nil {
		return err
	}
	if result.Status == GateStatusPending {
		return fmt.Errorf("pending result must suspend a check")
	}
	check, err := attempt.currentGateCheck(result.CheckID)
	if err != nil {
		return err
	}
	if check.GateID != result.GateID || (check.State != GateCheckRunning && check.State != GateCheckPending) {
		return fmt.Errorf("check %q cannot accept result", result.CheckID)
	}
	attempt.recordGateResult(result)
	check.State = GateCheckFinished
	check.Continuation = ""
	return nil
}

func (r *WorkflowRun) checkingAttempt(stageID identity.StageID, attemptID identity.StageAttemptID) (*StageRun, *StageAttempt, error) {
	stage, attempt, err := r.currentAttempt(stageID, attemptID)
	if err != nil {
		return nil, nil, err
	}
	if stage.Status != StageStatusChecking || attempt.Status != AttemptStatusChecking {
		return nil, nil, fmt.Errorf("attempt %q is not awaiting checks", attemptID)
	}
	return stage, attempt, nil
}

func (r *WorkflowRun) hasGateResult(ref GateResultRef) bool {
	stage, exists := r.StageRuns[ref.StageID]
	if !exists {
		return false
	}
	attempt := stage.attempt(ref.AttemptID)
	if attempt == nil {
		return false
	}
	return attempt.hasGateResult(ref.ResultID)
}
