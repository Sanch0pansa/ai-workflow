package run_test

import (
	"testing"

	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
)

func TestWaveWaitsForAllResultsAndCollectsRejections(t *testing.T) {
	w := exampleWorkflow()
	def := w.StageDefinitions["implement"]
	tests := def.Gates["tests"]
	tests.Config.Executable = "true"
	def.Gates["tests"] = tests
	w.StageDefinitions["implement"] = def
	r := newRun(t, w)
	submitPlan(t, w, r, "plan-1", "architecture-1")
	submitImplementation(t, w, r, "implement-1", "1")
	ids := map[identity.GateID]identity.GateCheckID{"tests": "check-tests", "review": "check-review"}
	must(t, r.StartGateWave(w, "implement", "implement-1", "wave-1", ids))
	for _, id := range ids {
		must(t, r.StartGateCheck(w, "implement", "implement-1", "wave-1", id))
	}
	result := gateResult("tests-rejected", "tests", run.GateStatusRejected, "code-1")
	result.CheckID = ids["tests"]
	must(t, r.RecordGateResult(w, "implement", "implement-1", result))
	must(t, r.RecordGateResult(w, "implement", "implement-1", result))
	if err := r.FinishGateWave(w, "implement", "implement-1", "wave-1"); err == nil {
		t.Fatal("finished before all checks")
	}
	pending := gateResult("pending", "review", run.GateStatusPending, "notes-1")
	pending.CheckID = ids["review"]
	must(t, r.SuspendGateCheck(w, "implement", "implement-1", ids["review"], "question-1", pending))
	must(t, r.SuspendGateCheck(w, "implement", "implement-1", ids["review"], "question-1", pending))
	conflict := pending
	conflict.Content = "different"
	if err := r.SuspendGateCheck(w, "implement", "implement-1", ids["review"], "question-1", conflict); err == nil {
		t.Fatal("accepted conflicting suspension")
	}
	if err := r.SuspendGateCheck(w, "implement", "implement-1", ids["review"], "other-question", pending); err == nil {
		t.Fatal("accepted conflicting continuation")
	}
	if len(r.StageRuns["implement"].Attempts[0].GateResults) != 2 {
		t.Fatal("duplicate suspension was recorded")
	}
	if err := r.FinishGateWave(w, "implement", "implement-1", "wave-1"); err == nil {
		t.Fatal("finished while pending")
	}
	must(t, r.StartGateCheck(w, "implement", "implement-1", "wave-1", ids["review"]))
	second := gateResult("review-rejected", "review", run.GateStatusRejected, "notes-1")
	second.CheckID = ids["review"]
	must(t, r.RecordGateResult(w, "implement", "implement-1", second))
	must(t, r.FinishGateWave(w, "implement", "implement-1", "wave-1"))
	feedback := r.StageRuns["implement"].PendingFeedback
	if len(feedback.GateResults) != 2 || feedback.GateResults[0].ResultID != "review-rejected" || feedback.GateResults[1].ResultID != "tests-rejected" {
		t.Fatalf("unexpected feedback: %+v", feedback)
	}
}

func TestReadyGateIDsWaitForDependencies(t *testing.T) {
	a := run.StageAttempt{Definition: workflow.StageDefinition{Gates: map[identity.GateID]workflow.Gate{"a": {}, "b": {DependsOn: []identity.GateID{"a"}}}}}
	if got := a.ReadyGateIDs(); len(got) != 1 || got[0] != "a" {
		t.Fatalf("ready gates: %v", got)
	}
}

func TestWaveRetryKeepsHistoryAndDoesNotRepeatApprovedChecks(t *testing.T) {
	w := exampleWorkflow()
	def := w.StageDefinitions["implement"]
	tests := def.Gates["tests"]
	tests.Config.Executable = "true"
	def.Gates["tests"] = tests
	w.StageDefinitions["implement"] = def
	r := newRun(t, w)
	submitPlan(t, w, r, "plan-1", "architecture-1")
	submitImplementation(t, w, r, "implement-1", "1")
	ids := map[identity.GateID]identity.GateCheckID{"tests": "test-1", "review": "review-1"}
	must(t, r.StartGateWave(w, "implement", "implement-1", "wave-1", ids))
	for _, id := range ids {
		must(t, r.StartGateCheck(w, "implement", "implement-1", "wave-1", id))
	}
	failed := gateResult("error", "tests", run.GateStatusError, "code-1")
	failed.CheckID = ids["tests"]
	approved := gateResult("approved", "review", run.GateStatusApproved, "notes-1")
	approved.CheckID = ids["review"]
	must(t, r.RecordGateResult(w, "implement", "implement-1", failed))
	must(t, r.RecordGateResult(w, "implement", "implement-1", approved))
	if err := r.FinishGateWave(w, "implement", "implement-1", "wave-1"); err == nil {
		t.Fatal("error wave finished")
	}
	must(t, r.RetryGateChecks(w, "implement", "implement-1", "wave-1", map[identity.GateID]identity.GateCheckID{"tests": "test-2"}))
	must(t, r.StartGateCheck(w, "implement", "implement-1", "wave-1", "test-2"))
	passed := gateResult("passed", "tests", run.GateStatusApproved, "code-1")
	passed.CheckID = "test-2"
	must(t, r.RecordGateResult(w, "implement", "implement-1", passed))
	must(t, r.FinishGateWave(w, "implement", "implement-1", "wave-1"))
	attempt := r.StageRuns["implement"].Attempts[0]
	if attempt.Status != run.AttemptStatusApproved || len(attempt.GateResults) != 3 || len(attempt.GateWaves[0].Checks) != 3 {
		t.Fatalf("unexpected attempt: %+v", attempt)
	}
}
