package app

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

type waveExecutor func(context.Context, GateRequest) (GateExecution, error)

func (f waveExecutor) Execute(ctx context.Context, request GateRequest) (GateExecution, error) {
	return f(ctx, request)
}

func TestGateWaveRunsConcurrentlyAndWaitsBeforeDependent(t *testing.T) {
	w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{
		"a": {Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"out"}},
		"b": {Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"out"}},
		"c": {Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"out"}, DependsOn: []identity.GateID{"a"}},
	}}}}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan identity.GateID, 3)
	release := make(chan struct{})
	gate := waveExecutor(func(ctx context.Context, request GateRequest) (GateExecution, error) {
		started <- request.Gate.ID
		if request.Gate.ID != "c" {
			select {
			case <-release:
			case <-ctx.Done():
				return GateExecution{}, ctx.Err()
			}
		}
		return GateExecution{Status: run.GateStatusApproved}, nil
	})
	stage := testExecutor(func(context.Context, run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
		return map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}, nil
	})
	service := newTestService(&testStore{w: w, r: r}, stage, map[workflow.GateType]GateExecutor{workflow.GateTypeHuman: gate})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- service.Execute(ctx, "w", "r") }()
	for i := 0; i < 2; i++ {
		select {
		case id := <-started:
			if id == "c" {
				t.Fatal("dependent started before wave finished")
			}
		case <-ctx.Done():
			t.Fatal("checks did not start concurrently")
		}
	}
	select {
	case id := <-started:
		t.Fatal(fmt.Sprintf("unexpected early check %s", id))
	default:
	}
	close(release)
	select {
	case id := <-started:
		if id != "c" {
			t.Fatalf("unexpected check %s", id)
		}
	case <-ctx.Done():
		t.Fatal("dependent did not start")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestGatePersistenceFailureTakesPriorityOverCancellation(t *testing.T) {
	w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"review": {Type: workflow.GateTypeHuman, OutputPorts: []identity.PortName{"out"}}}}}}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	gate := waveExecutor(func(ctx context.Context, _ GateRequest) (GateExecution, error) {
		close(started)
		<-ctx.Done()
		return GateExecution{}, errors.Join(ctx.Err(), ErrGatePersistence)
	})
	stage := testExecutor(func(context.Context, run.StageAttempt) (map[identity.PortName]artifact.Artifact, error) {
		return map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}, nil
	})
	service := newTestService(&testStore{w: w, r: r}, stage, map[workflow.GateType]GateExecutor{workflow.GateTypeHuman: gate})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- service.Execute(ctx, "w", "r") }()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, ErrGatePersistence) {
		t.Fatalf("persistence error lost: %v", err)
	}
}
