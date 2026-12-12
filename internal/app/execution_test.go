package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

type testStore struct {
	w     *workflow.Workflow
	r     *run.WorkflowRun
	saves int
}

func (s *testStore) ReadDeclaration(identity.WorkflowID) (*workflow.Workflow, error) { return s.w, nil }
func (s *testStore) ReadRun(identity.WorkflowRunID) (*run.WorkflowRun, error)        { return s.r, nil }
func (s *testStore) SaveRun(*run.WorkflowRun) error                                  { s.saves++; return nil }
func (s *testStore) SaveArtifact(*artifact.Artifact) error                           { return nil }
func (s *testStore) ReadArtifact(identity.ArtifactID) (*artifact.Artifact, error)    { return nil, nil }

type testExecutor func(context.Context, run.StageAttempt) (map[identity.PortName]artifact.Artifact, error)

func (f testExecutor) Execute(ctx context.Context, a run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
	return f(ctx, a)
}

type testExecutionPorts struct {
	execute testExecutor
	outputs map[identity.PortName]artifact.Artifact
}

func (p *testExecutionPorts) PrepareWorkspace(context.Context, run.StageAttempt) (Workspace, error) {
	return Workspace{}, nil
}
func (p *testExecutionPorts) MaterializeInputs(context.Context, run.StageAttempt, Workspace) (MaterializedInputs, error) {
	return MaterializedInputs{}, nil
}
func (p *testExecutionPorts) Execute(ctx context.Context, attempt run.StageAttempt, _ Workspace, _ MaterializedInputs) StageExecutionResult {
	var err error
	p.outputs, err = p.execute(ctx, attempt)
	if err != nil {
		return StageExecutionResult{Status: StageExecutionFailed, Err: err}
	}
	return StageExecutionResult{Status: StageExecutionCompleted}
}
func (p *testExecutionPorts) CollectOutputs(context.Context, run.StageAttempt, Workspace, MaterializedInputs) (map[identity.PortName]artifact.Artifact, error) {
	return p.outputs, nil
}

func newTestService(store *testStore, execute testExecutor, gates map[workflow.GateType]GateExecutor) *StagesExecutionService {
	ports := &testExecutionPorts{execute: execute}
	return NewExecuteCurrentStage(store, store, ports, ports, ports, gates)
}

func TestExecuteStageAttempt(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "failure"}[fail], func(t *testing.T) {
			w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}}}}
			w.AssignIDs()
			r, err := run.NewWorkflowRun("r", w, nil)
			if err != nil {
				t.Fatal(err)
			}
			store := &testStore{w: w, r: r}
			failure := errors.New("executor failed")
			executor := testExecutor(func(_ context.Context, a run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
				if a.ID == "" || a.Definition.ID != "stage" || store.saves < 2 {
					t.Fatalf("attempt not started and saved: %+v", a)
				}
				if fail {
					return nil, failure
				}
				return map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}, nil
			})
			err = newTestService(store, executor, nil).Execute(context.Background(), "w", "r")
			if fail {
				if !errors.Is(err, failure) || r.StageRuns["stage"].Attempts[0].Status != run.AttemptStatusFailed {
					t.Fatalf("failure not recorded: %v %+v", err, r.StageRuns["stage"])
				}
			} else if err != nil || r.Status != run.RunStatusCompleted || r.Outputs["result"] != "a" {
				t.Fatalf("output not submitted: %v %+v", err, r)
			}
			if store.saves != 3 {
				t.Fatalf("got %d saves", store.saves)
			}
		})
	}
}

type gateExecutorFunc func(context.Context, workflow.Gate, []artifact.Artifact) (run.GateResult, error)

func (f gateExecutorFunc) Execute(ctx context.Context, request GateRequest) (GateExecution, error) {
	values := make([]artifact.Artifact, 0, len(request.Outputs))
	for _, output := range request.Outputs {
		values = append(values, output.Artifact)
	}
	result, err := f(ctx, request.Gate, values)
	continuation := ""
	if result.Status == run.GateStatusPending {
		continuation = "test-question"
	}
	return GateExecution{Status: result.Status, Content: result.Content, Continuation: continuation}, err
}

func TestExecuteGatesAndRetryWithFeedback(t *testing.T) {
	w := &workflow.Workflow{
		ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}},
		Outputs:          map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}},
		StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {AttemptLimit: 2, Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"review": {Type: workflow.GateTypeAgent, OutputPorts: []identity.PortName{"out"}}}}},
	}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	store := &testStore{w: w, r: r}
	attempts, checks := 0, 0
	executor := testExecutor(func(_ context.Context, a run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
		attempts++
		if attempts == 2 && (a.Feedback.Reason != "revise" || len(a.Feedback.GateResults) != 1 || a.PreviousOutputs["out"] != "first") {
			t.Fatalf("missing retry context: %+v", a)
		}
		id := identity.ArtifactID("first")
		if attempts == 2 {
			id = "second"
		}
		return map[identity.PortName]artifact.Artifact{"out": {ID: id, ArtifactSpecID: "doc"}}, nil
	})
	gate := gateExecutorFunc(func(_ context.Context, g workflow.Gate, values []artifact.Artifact) (run.GateResult, error) {
		checks++
		if g.ID != "review" || len(values) != 1 {
			t.Fatalf("wrong gate input: %+v %+v", g, values)
		}
		if checks == 1 {
			return run.GateResult{Status: run.GateStatusRejected, Content: "revise"}, nil
		}
		if values[0].ID != "second" {
			t.Fatalf("wrong artifact: %+v", values)
		}
		return run.GateResult{Status: run.GateStatusApproved}, nil
	})
	err = newTestService(store, executor, map[workflow.GateType]GateExecutor{workflow.GateTypeAgent: gate}).Execute(context.Background(), "w", "r")
	if err != nil || r.Status != run.RunStatusCompleted || attempts != 2 || checks != 2 {
		t.Fatalf("run=%+v attempts=%d checks=%d err=%v", r, attempts, checks, err)
	}
}

func TestResumePendingGateWithoutReexecutingStage(t *testing.T) {
	w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"review": {Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"out"}}}}}}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	store := &testStore{w: w, r: r}
	executions, checks := 0, 0
	executor := testExecutor(func(context.Context, run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
		executions++
		return map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}, nil
	})
	gate := gateExecutorFunc(func(context.Context, workflow.Gate, []artifact.Artifact) (run.GateResult, error) {
		checks++
		if checks == 1 {
			return run.GateResult{Status: run.GateStatusPending}, nil
		}
		return run.GateResult{Status: run.GateStatusApproved}, nil
	})
	service := newTestService(store, executor, map[workflow.GateType]GateExecutor{workflow.GateTypeHuman: gate})
	if err := service.Execute(context.Background(), "w", "r"); !errors.Is(err, ErrGateWaiting) {
		t.Fatalf("expected waiting, got %v", err)
	}
	if err := service.Execute(context.Background(), "w", "r"); err != nil {
		t.Fatal(err)
	}
	if executions != 1 || checks != 2 || r.Status != run.RunStatusCompleted {
		t.Fatalf("execution=%d checks=%d status=%s", executions, checks, r.Status)
	}
}

type workspacePorts struct {
	calls  []string
	result StageExecutionResult
}

func (p *workspacePorts) PrepareWorkspace(context.Context, run.StageAttempt) (Workspace, error) {
	p.calls = append(p.calls, "prepare")
	return Workspace{Directory: "/workspace"}, nil
}
func (p *workspacePorts) MaterializeInputs(_ context.Context, _ run.StageAttempt, w Workspace) (MaterializedInputs, error) {
	p.calls = append(p.calls, "materialize")
	if w.Directory != "/workspace" {
		return MaterializedInputs{}, errors.New("wrong workspace")
	}
	return MaterializedInputs{}, nil
}
func (p *workspacePorts) Execute(context.Context, run.StageAttempt, Workspace, MaterializedInputs) StageExecutionResult {
	p.calls = append(p.calls, "execute")
	return p.result
}
func (p *workspacePorts) CollectOutputs(context.Context, run.StageAttempt, Workspace, MaterializedInputs) (map[identity.PortName]artifact.Artifact, error) {
	p.calls = append(p.calls, "collect")
	return map[identity.PortName]artifact.Artifact{"out": {ID: "result", ArtifactSpecID: "doc"}}, nil
}

func TestServiceCoordinatesWorkspaceAndDoesNotCollectWhileWaiting(t *testing.T) {
	for _, waiting := range []bool{false, true} {
		w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}}}}
		w.AssignIDs()
		r, err := run.NewWorkflowRun("r", w, nil)
		if err != nil {
			t.Fatal(err)
		}
		store := &testStore{w: w, r: r}
		ports := &workspacePorts{result: StageExecutionResult{Status: StageExecutionCompleted}}
		if waiting {
			ports.result = StageExecutionResult{Status: StageExecutionWaiting}
		}
		service := NewExecuteCurrentStage(store, store, ports, ports, ports, nil)
		err = service.Execute(context.Background(), "w", "r")
		if waiting && !errors.Is(err, ErrStageWaiting) {
			t.Fatalf("expected waiting: %v", err)
		}
		if !waiting && err != nil {
			t.Fatal(err)
		}
		expected := []string{"prepare", "materialize", "execute"}
		if !waiting {
			expected = append(expected, "collect")
		}
		if !slices.Equal(ports.calls, expected) {
			t.Fatalf("calls = %v", ports.calls)
		}
	}
}

func TestStageExecutionOutcomesControlAttemptAndCollection(t *testing.T) {
	cause := errors.New("execution stopped")
	cases := []struct {
		name       string
		result     StageExecutionResult
		wantStatus run.AttemptStatus
		wantErr    error
	}{
		{"waiting", StageExecutionResult{Status: StageExecutionWaiting, Err: cause}, run.AttemptStatusRunning, ErrStageWaiting},
		{"cancelled", StageExecutionResult{Status: StageExecutionCancelled, Err: context.Canceled}, run.AttemptStatusRunning, context.Canceled},
		{"interrupted", StageExecutionResult{Status: StageExecutionInterrupted, Err: cause}, run.AttemptStatusRunning, cause},
		{"failed", StageExecutionResult{Status: StageExecutionFailed, Err: cause}, run.AttemptStatusFailed, cause},
		{"invalid", StageExecutionResult{Status: "invalid"}, run.AttemptStatusFailed, nil},
		{"failure without cause", StageExecutionResult{Status: StageExecutionFailed}, run.AttemptStatusFailed, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}}}}
			w.AssignIDs()
			r, err := run.NewWorkflowRun("r", w, nil)
			if err != nil {
				t.Fatal(err)
			}
			store := &testStore{w: w, r: r}
			ports := &workspacePorts{result: tc.result}
			err = NewExecuteCurrentStage(store, store, ports, ports, ports, nil).Execute(context.Background(), "w", "r")
			if err == nil || (tc.wantErr != nil && !errors.Is(err, tc.wantErr)) {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := r.StageRuns["stage"].Attempts[0].Status; got != tc.wantStatus {
				t.Fatalf("attempt status = %q, want %q", got, tc.wantStatus)
			}
			if slices.Contains(ports.calls, "collect") {
				t.Fatal("collected outputs for unfinished execution")
			}
		})
	}
}
