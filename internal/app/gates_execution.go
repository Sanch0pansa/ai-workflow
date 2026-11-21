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

// ErrGateWaiting indicates a check has not yet produced a final verdict.
var ErrGateWaiting = errors.New("gate is waiting for a verdict")

func currentCheckingAttempt(w *workflow.Workflow, r *run.WorkflowRun) (run.StageAttempt, bool) {
	ids := w.RequiredStageIDs()
	slices.Sort(ids)
	for _, id := range ids {
		stage := r.StageRuns[id]
		if stage.Status != run.StageStatusChecking {
			continue
		}
		for _, attempt := range stage.Attempts {
			if attempt.ID == stage.CurrentAttemptID && attempt.Status == run.AttemptStatusChecking {
				return attempt.Snapshot(), true
			}
		}
	}
	return run.StageAttempt{}, false
}

func (e *StagesExecutionService) executeGates(ctx context.Context, w *workflow.Workflow, r *run.WorkflowRun, attempt run.StageAttempt) error {
	ids := make([]identity.GateID, 0, len(attempt.Definition.Gates))
	for id := range attempt.Definition.Gates {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	latest := make(map[identity.GateID]run.GateStatus)
	for _, result := range attempt.GateResults {
		latest[result.GateID] = result.Status
	}
	for _, id := range ids {
		if latest[id] == run.GateStatusApproved {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		gate := attempt.Definition.Gates[id]
		executor := e.gateExecutors[gate.Type]
		if executor == nil {
			return fmt.Errorf("gate %q: executor for %q is not configured", id, gate.Type)
		}
		artifacts, err := gateArtifacts(r, attempt, gate)
		if err != nil {
			return err
		}
		result, err := executor.Execute(ctx, gate, artifacts)
		if err != nil {
			return fmt.Errorf("execute gate %q: %w", id, err)
		}
		if err := completeGateResult(&result, id, artifacts); err != nil {
			return err
		}
		if err := r.RecordGateResult(w, attempt.Definition.ID, attempt.ID, result); err != nil {
			return fmt.Errorf("record gate %q: %w", id, err)
		}
		if err := e.runStore.SaveRun(r); err != nil {
			return fmt.Errorf("save gate %q result: %w", id, err)
		}
		switch result.Status {
		case run.GateStatusRejected:
			return nil
		case run.GateStatusPending:
			return fmt.Errorf("gate %q: %w", id, ErrGateWaiting)
		case run.GateStatusError:
			return fmt.Errorf("gate %q failed to run: %s", id, result.Content)
		}
	}
	return nil
}

func gateArtifacts(r *run.WorkflowRun, attempt run.StageAttempt, gate workflow.Gate) ([]artifact.Artifact, error) {
	values := make([]artifact.Artifact, 0, len(gate.OutputPorts))
	for _, port := range gate.OutputPorts {
		id, ok := attempt.Outputs[port]
		if !ok {
			return nil, fmt.Errorf("gate %q: missing output %q", gate.ID, port)
		}
		value, ok := r.Artifacts[id]
		if !ok {
			return nil, fmt.Errorf("gate %q: missing artifact %q", gate.ID, id)
		}
		values = append(values, value)
	}
	return values, nil
}

func completeGateResult(result *run.GateResult, gateID identity.GateID, artifacts []artifact.Artifact) error {
	if result.ID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return fmt.Errorf("generate gate result ID: %w", err)
		}
		result.ID = identity.GateResultID(hex.EncodeToString(id[:]))
	}
	if result.GateID == "" {
		result.GateID = gateID
	}
	if result.GateID != gateID {
		return fmt.Errorf("gate %q returned result for gate %q", gateID, result.GateID)
	}
	if result.ArtifactIDs == nil {
		for _, value := range artifacts {
			result.ArtifactIDs = append(result.ArtifactIDs, value.ID)
		}
	}
	return nil
}
