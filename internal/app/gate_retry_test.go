package app

import (
	"testing"

	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

func TestRetryGateChecksSchedulesOnlyExplicitFailedChecks(t *testing.T) {
	w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "stage", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"test": {Type: workflow.GateTypeCmd, OutputPorts: []identity.PortName{"out"}, Config: workflow.GateConfig{Executable: "true"}}}}}}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.StartAttempt(w, "stage", "attempt")
	if err != nil {
		t.Fatal(err)
	}
	if err = r.SubmitOutputs(w, "stage", "attempt", map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}); err != nil {
		t.Fatal(err)
	}
	if err = r.StartGateWave(w, "stage", "attempt", "wave", map[identity.GateID]identity.GateCheckID{"test": "check"}); err != nil {
		t.Fatal(err)
	}
	if err = r.StartGateCheck(w, "stage", "attempt", "wave", "check"); err != nil {
		t.Fatal(err)
	}
	if err = r.InterruptGateCheck(w, "stage", "attempt", "check"); err != nil {
		t.Fatal(err)
	}
	store := &testStore{w: w, r: r}
	if err = RetryGateChecks(store, store, "w", "r", "stage", []identity.GateID{"test"}); err != nil {
		t.Fatal(err)
	}
	checks := r.StageRuns["stage"].Attempts[0].GateWaves[0].Checks
	if store.saves != 1 || len(checks) != 2 || checks[1].State != run.GateCheckQueued || checks[1].ID == checks[0].ID {
		t.Fatalf("retry not saved: %+v", checks)
	}
	if err = RetryGateChecks(store, store, "w", "r", "stage", []identity.GateID{"test"}); err == nil {
		t.Fatal("queued check retried")
	}
	if store.saves != 1 {
		t.Fatal("saved invalid retry")
	}
}
