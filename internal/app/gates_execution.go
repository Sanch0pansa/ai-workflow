package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

var ErrGateWaiting = errors.New("gate is waiting for a verdict")
var ErrGateInterrupted = errors.New("gate check requires an explicit retry")
var ErrGatePersistence = errors.New("gate persistence failed")

func currentCheckingAttempt(w *workflow.Workflow, r *run.WorkflowRun) (run.StageAttempt, bool) {
	ids := w.RequiredStageIDs()
	slices.Sort(ids)
	for _, id := range ids {
		stage := r.StageRuns[id]
		if stage == nil || stage.Status != run.StageStatusChecking {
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

func newGateID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}

func (e *StagesExecutionService) executeGates(ctx context.Context, w *workflow.Workflow, r *run.WorkflowRun, attempt run.StageAttempt) error {
	wave, err := e.loadOrStartWave(w, r, attempt)
	if err != nil {
		return err
	}
	workspace, err := e.workspaceManager.PrepareWorkspace(ctx, attempt)
	if err != nil {
		return fmt.Errorf("prepare gate workspace: %w", err)
	}
	return e.runWaveChecks(ctx, w, r, attempt, wave, workspace)
}

func (e *StagesExecutionService) loadOrStartWave(w *workflow.Workflow, r *run.WorkflowRun, attempt run.StageAttempt) (run.GateWave, error) {
	for _, wave := range attempt.GateWaves {
		if !wave.Closed {
			return wave, nil
		}
	}
	waveID, err := newGateID()
	if err != nil {
		return run.GateWave{}, err
	}
	ids := make(map[identity.GateID]identity.GateCheckID)
	for _, gateID := range attempt.ReadyGateIDs() {
		id, err := newGateID()
		if err != nil {
			return run.GateWave{}, err
		}
		ids[gateID] = identity.GateCheckID(id)
	}
	if err := r.StartGateWave(w, attempt.Definition.ID, attempt.ID, identity.GateWaveID(waveID), ids); err != nil {
		return run.GateWave{}, err
	}
	if err := e.runStore.SaveRun(r); err != nil {
		return run.GateWave{}, err
	}
	updated, _ := currentCheckingAttempt(w, r)
	for _, wave := range updated.GateWaves {
		if !wave.Closed {
			return wave, nil
		}
	}
	return run.GateWave{}, errors.New("started gate wave not found")
}

type gateCallResult struct {
	request   GateRequest
	execution GateExecution
	err       error
}

func (e *StagesExecutionService) runWaveChecks(ctx context.Context, w *workflow.Workflow, r *run.WorkflowRun, attempt run.StageAttempt, wave run.GateWave, workspace Workspace) error {
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan gateCallResult, len(wave.Checks))
	latest := make(map[identity.GateID]run.GateCheck)
	for _, check := range wave.Checks {
		latest[check.GateID] = check
	}
	ids := make([]identity.GateID, 0, len(latest))
	for id := range latest {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	active := 0
	var failure error
	for _, id := range ids {
		check := latest[id]
		if check.State == run.GateCheckRunning {
			if err := r.InterruptGateCheck(w, attempt.Definition.ID, attempt.ID, check.ID); err != nil {
				failure = err
				break
			}
			if err := e.runStore.SaveRun(r); err != nil {
				failure = err
				break
			}
			continue
		}
		if check.State != run.GateCheckQueued && check.State != run.GateCheckPending {
			continue
		}
		request, err := gateRequest(r, attempt, wave.ID, check, workspace)
		if err != nil {
			failure = err
			break
		}
		executor := e.gateExecutors[request.Gate.Type]
		if check.State == run.GateCheckQueued {
			if err := r.StartGateCheck(w, attempt.Definition.ID, attempt.ID, wave.ID, check.ID); err != nil {
				failure = err
				break
			}
			if err := e.runStore.SaveRun(r); err != nil {
				failure = err
				break
			}
		}
		active++
		go func() {
			if executor == nil {
				results <- gateCallResult{request: request, err: fmt.Errorf("gate %q: executor for %q is not configured", request.Gate.ID, request.Gate.Type)}
				return
			}
			execution, err := executor.Execute(callCtx, request)
			results <- gateCallResult{request, execution, err}
		}()
	}
	if failure != nil {
		cancel()
	}
	for range active {
		result := <-results
		if failure != nil {
			continue
		}
		if errors.Is(result.err, agent.ErrSessionPersistence) || errors.Is(result.err, ErrGatePersistence) {
			failure = result.err
			cancel()
			continue
		}
		if ctx.Err() != nil && errors.Is(result.err, ctx.Err()) {
			continue
		}
		if err := e.recordGateExecution(w, r, result); err != nil {
			failure = err
			cancel()
		}
	}
	if failure != nil {
		return failure
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	updated, ok := currentCheckingAttempt(w, r)
	if !ok {
		return nil
	}
	for _, current := range updated.GateWaves {
		if current.ID != wave.ID {
			continue
		}
		last := make(map[identity.GateID]run.GateCheck)
		for _, check := range current.Checks {
			last[check.GateID] = check
		}
		for _, check := range last {
			switch check.State {
			case run.GateCheckPending:
				return ErrGateWaiting
			case run.GateCheckInterrupted, run.GateCheckRunning:
				return ErrGateInterrupted
			}
		}
	}
	if err := r.FinishGateWave(w, attempt.Definition.ID, attempt.ID, wave.ID); err != nil {
		return err
	}
	return e.runStore.SaveRun(r)
}

func gateRequest(r *run.WorkflowRun, attempt run.StageAttempt, waveID identity.GateWaveID, check run.GateCheck, workspace Workspace) (GateRequest, error) {
	gate := attempt.Definition.Gates[check.GateID]
	gate.OutputPorts = slices.Clone(gate.OutputPorts)
	gate.DependsOn = slices.Clone(gate.DependsOn)
	gate.Config.Args = slices.Clone(gate.Config.Args)
	gate.Params = maps.Clone(gate.Params)
	request := GateRequest{RunID: r.ID, StageID: attempt.Definition.ID, AttemptID: attempt.ID, WaveID: waveID, CheckID: check.ID, Gate: gate, Workspace: workspace, Continuation: check.Continuation}
	for _, port := range gate.OutputPorts {
		id, ok := attempt.Outputs[port]
		if !ok {
			return request, fmt.Errorf("gate %q: missing output %q", gate.ID, port)
		}
		value, ok := r.Artifacts[id]
		if !ok {
			return request, fmt.Errorf("gate %q: missing artifact %q", gate.ID, id)
		}
		if value.Diff != nil {
			diff := *value.Diff
			value.Diff = &diff
		}
		request.Outputs = append(request.Outputs, GateOutput{Port: port, Artifact: value})
	}
	return request, nil
}

func (e *StagesExecutionService) recordGateExecution(w *workflow.Workflow, r *run.WorkflowRun, call gateCallResult) error {
	id, err := newGateID()
	if err != nil {
		return err
	}
	result := run.GateResult{ID: identity.GateResultID(id), CheckID: call.request.CheckID, GateID: call.request.Gate.ID, Status: call.execution.Status, Content: call.execution.Content}
	for _, output := range call.request.Outputs {
		result.ArtifactIDs = append(result.ArtifactIDs, output.Artifact.ID)
	}
	if call.err != nil {
		result.Status = run.GateStatusError
		result.Content = call.err.Error()
	}
	if result.Status == run.GateStatusPending {
		err = r.SuspendGateCheck(w, call.request.StageID, call.request.AttemptID, call.request.CheckID, call.execution.Continuation, result)
	} else {
		err = r.RecordGateResult(w, call.request.StageID, call.request.AttemptID, result)
	}
	if err != nil {
		return err
	}
	return e.runStore.SaveRun(r)
}
