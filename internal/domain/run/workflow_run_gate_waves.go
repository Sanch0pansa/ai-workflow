package run

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/workflow"
)

// ReadyGateIDs returns gates not yet assigned to a wave whose dependencies passed.
func (a *StageAttempt) ReadyGateIDs() []identity.GateID {
	started := make(map[identity.GateID]bool)
	for _, wave := range a.GateWaves {
		for _, check := range wave.Checks {
			started[check.GateID] = true
		}
	}
	statuses := a.latestGateStatuses()
	var ready []identity.GateID
	for id, gate := range a.Definition.Gates {
		if started[id] {
			continue
		}
		approved := true
		for _, dependency := range gate.DependsOn {
			if statuses[dependency] != GateStatusApproved {
				approved = false
				break
			}
		}
		if approved {
			ready = append(ready, id)
		}
	}
	slices.Sort(ready)
	return ready
}

func (r *WorkflowRun) StartGateWave(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, waveID identity.GateWaveID, checkIDs map[identity.GateID]identity.GateCheckID) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	_, a, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	if waveID == "" || a.openGateWave() != nil {
		return fmt.Errorf("invalid wave ID or an open wave exists")
	}
	for _, wave := range a.GateWaves {
		if wave.ID == waveID {
			return fmt.Errorf("wave ID %q already used", waveID)
		}
	}
	ready := a.ReadyGateIDs()
	if len(ready) == 0 || len(ready) != len(checkIDs) {
		return fmt.Errorf("check IDs must match ready gates")
	}
	if err := a.validateNewCheckIDs(checkIDs, ready); err != nil {
		return err
	}
	wave := GateWave{ID: waveID}
	for _, id := range ready {
		wave.Checks = append(wave.Checks, GateCheck{ID: checkIDs[id], GateID: id, State: GateCheckQueued})
	}
	a.GateWaves = append(a.GateWaves, wave)
	return nil
}

func (a *StageAttempt) validateNewCheckIDs(ids map[identity.GateID]identity.GateCheckID, gates []identity.GateID) error {
	used := make(map[identity.GateCheckID]bool)
	for _, wave := range a.GateWaves {
		for _, check := range wave.Checks {
			used[check.ID] = true
		}
	}
	for _, gate := range gates {
		id := ids[gate]
		if id == "" || used[id] {
			return fmt.Errorf("missing or duplicate check ID for gate %q", gate)
		}
		used[id] = true
	}
	return nil
}

func (a *StageAttempt) currentGateCheck(id identity.GateCheckID) (*GateCheck, error) {
	wave := a.openGateWave()
	if wave == nil {
		return nil, fmt.Errorf("no open gate wave")
	}
	for _, check := range wave.latestChecks() {
		if check.ID == id {
			return check, nil
		}
	}
	return nil, fmt.Errorf("check %q is not current in the open wave", id)
}

func (r *WorkflowRun) StartGateCheck(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, waveID identity.GateWaveID, checkID identity.GateCheckID) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	_, a, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	wave := a.openGateWave()
	if wave == nil || wave.ID != waveID {
		return fmt.Errorf("wave %q is not open", waveID)
	}
	check, err := a.currentGateCheck(checkID)
	if err != nil {
		return err
	}
	if check.State != GateCheckQueued && check.State != GateCheckPending {
		return fmt.Errorf("check %q is not queued or pending", checkID)
	}
	check.State = GateCheckRunning
	return nil
}

func (r *WorkflowRun) InterruptGateCheck(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, checkID identity.GateCheckID) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	_, a, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	check, err := a.currentGateCheck(checkID)
	if err != nil {
		return err
	}
	if check.State != GateCheckRunning {
		return fmt.Errorf("check %q is not running", checkID)
	}
	check.State = GateCheckInterrupted
	return nil
}

func (r *WorkflowRun) SuspendGateCheck(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, checkID identity.GateCheckID, continuation string, result GateResult) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	_, a, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	check, err := a.currentGateCheck(checkID)
	if err != nil {
		return err
	}
	if continuation == "" || result.CheckID != checkID || result.GateID != check.GateID || result.Status != GateStatusPending || (check.State != GateCheckRunning && check.State != GateCheckPending) {
		return fmt.Errorf("invalid suspension for check %q", checkID)
	}
	for _, existing := range a.GateResults {
		if existing.ID != result.ID {
			continue
		}
		if check.State == GateCheckPending && check.Continuation == continuation && reflect.DeepEqual(existing, result) {
			return nil
		}
		return fmt.Errorf("gate result ID %q conflicts with existing result", result.ID)
	}
	if err := a.validateGateResult(result); err != nil {
		return err
	}
	a.recordGateResult(result)
	check.State = GateCheckPending
	check.Continuation = continuation
	return nil
}

func (r *WorkflowRun) RetryGateChecks(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, waveID identity.GateWaveID, ids map[identity.GateID]identity.GateCheckID) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	_, a, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	wave := a.openGateWave()
	if wave == nil || wave.ID != waveID || len(ids) == 0 {
		return fmt.Errorf("invalid retry wave")
	}
	latest := wave.latestChecks()
	gates := make([]identity.GateID, 0, len(ids))
	for gate, check := range latest {
		result := a.resultForCheck(check.ID)
		if result != nil && result.Status == GateStatusRejected {
			return fmt.Errorf("cannot retry a rejected wave")
		}
		if _, ok := ids[gate]; ok {
			if check.State != GateCheckInterrupted && (result == nil || result.Status != GateStatusError) {
				return fmt.Errorf("gate %q is not retryable", gate)
			}
			gates = append(gates, gate)
		}
	}
	if len(gates) != len(ids) {
		return fmt.Errorf("retry contains unknown gates")
	}
	slices.Sort(gates)
	if err := a.validateNewCheckIDs(ids, gates); err != nil {
		return err
	}
	for _, gate := range gates {
		wave.Checks = append(wave.Checks, GateCheck{ID: ids[gate], GateID: gate, State: GateCheckQueued})
	}
	return nil
}

func (r *WorkflowRun) FinishGateWave(w *workflow.Workflow, stageID identity.StageID, attemptID identity.StageAttemptID, waveID identity.GateWaveID) error {
	if err := r.reconcileForUpdate(w); err != nil {
		return err
	}
	stage, a, err := r.checkingAttempt(stageID, attemptID)
	if err != nil {
		return err
	}
	wave := a.openGateWave()
	if wave == nil || wave.ID != waveID {
		return fmt.Errorf("wave %q is not open", waveID)
	}
	latest := wave.latestChecks()
	gates := make([]identity.GateID, 0, len(latest))
	for gate := range latest {
		gates = append(gates, gate)
	}
	slices.Sort(gates)
	var rejected []GateResult
	hasError := false
	for _, gate := range gates {
		check := latest[gate]
		result := a.resultForCheck(check.ID)
		if check.State != GateCheckFinished || result == nil {
			return fmt.Errorf("gate %q is unfinished", gate)
		}
		if result.Status == GateStatusRejected {
			rejected = append(rejected, *result)
		}
		if result.Status == GateStatusError {
			hasError = true
		}
	}
	if len(rejected) > 0 {
		wave.Closed = true
		a.Status = AttemptStatusRejected
		var reasons []string
		feedback := Feedback{}
		for _, result := range rejected {
			reasons = append(reasons, result.Content)
			feedback.GateResults = append(feedback.GateResults, GateResultRef{StageID: stageID, AttemptID: attemptID, ResultID: result.ID})
		}
		feedback.Reason = strings.Join(reasons, "\n")
		stage.PendingFeedback = feedback
		r.markForRetry(w, stage)
		r.refreshStatus(w)
		return nil
	}
	if hasError {
		return fmt.Errorf("gate wave has errors; retry required")
	}
	wave.Closed = true
	if a.allGatesApproved() {
		stage.approve(a)
	}
	r.refreshStatus(w)
	return nil
}
