package app

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
)

// RetryGateChecks schedules explicit retries of selected checks in the active wave.
func RetryGateChecks(declarations DeclarationStore, store RunStore, workflowID identity.WorkflowID, runID identity.WorkflowRunID, stageID identity.StageID, gates []identity.GateID) error {
	w, err := declarations.ReadDeclaration(workflowID)
	if err != nil {
		return err
	}
	r, err := store.ReadRun(runID)
	if err != nil {
		return err
	}
	if r.WorkflowID != workflowID {
		return fmt.Errorf("run %q belongs to workflow %q", runID, r.WorkflowID)
	}
	stage := r.StageRuns[stageID]
	if stage == nil {
		return fmt.Errorf("unknown stage %q", stageID)
	}
	var attempt *run.StageAttempt
	for i := range stage.Attempts {
		if stage.Attempts[i].ID == stage.CurrentAttemptID {
			attempt = &stage.Attempts[i]
			break
		}
	}
	if attempt == nil || stage.Status != run.StageStatusChecking || attempt.Status != run.AttemptStatusChecking {
		return fmt.Errorf("stage %q has no checking attempt", stageID)
	}
	var wave *run.GateWave
	for i := range attempt.GateWaves {
		if !attempt.GateWaves[i].Closed {
			wave = &attempt.GateWaves[i]
			break
		}
	}
	if wave == nil {
		return fmt.Errorf("stage %q has no open gate wave", stageID)
	}
	if len(gates) == 0 {
		return fmt.Errorf("at least one gate is required")
	}
	ids := make(map[identity.GateID]identity.GateCheckID, len(gates))
	for _, gate := range gates {
		if gate == "" {
			return fmt.Errorf("gate ID is required")
		}
		if _, exists := ids[gate]; exists {
			return fmt.Errorf("duplicate gate %q", gate)
		}
		var bytes [16]byte
		if _, err := rand.Read(bytes[:]); err != nil {
			return fmt.Errorf("generate check ID: %w", err)
		}
		ids[gate] = identity.GateCheckID(hex.EncodeToString(bytes[:]))
	}
	if err := r.RetryGateChecks(w, stageID, attempt.ID, wave.ID, ids); err != nil {
		return err
	}
	return store.SaveRun(r)
}
