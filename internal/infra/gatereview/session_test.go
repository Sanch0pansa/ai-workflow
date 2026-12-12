package gatereview

import (
	"context"
	"fmt"
	"testing"

	"ai-workflow/internal/agent"
	review "ai-workflow/internal/app/gates/agent"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/runstore"
)

type clientFunc func(context.Context, agent.TurnRequest, agent.ClientHooks) error

func (f clientFunc) RunTurn(ctx context.Context, r agent.TurnRequest, h agent.ClientHooks) error {
	return f(ctx, r, h)
}

type noAnswers struct{}

func (noAnswers) Find(context.Context, string) (human.Answer, bool, error) {
	return human.Answer{}, false, nil
}

func TestReviewSessionPersistsFinalResponseAndQuestion(t *testing.T) {
	ctx := context.Background()
	w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"out": {StageID: "s", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"s": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"review": {Type: workflow.GateTypeAgent, OutputPorts: []identity.PortName{"out"}, Config: workflow.GateConfig{PromptTemplate: "code-review"}}}}}}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.StartAttempt(w, "s", "attempt"); err != nil {
		t.Fatal(err)
	}
	if err = r.SubmitOutputs(w, "s", "attempt", map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}); err != nil {
		t.Fatal(err)
	}
	if err = r.StartGateWave(w, "s", "attempt", "wave", map[identity.GateID]identity.GateCheckID{"review": "check"}); err != nil {
		t.Fatal(err)
	}
	if err = r.StartGateCheck(w, "s", "attempt", "wave", "check"); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := runstore.CreateLocalFileRunStore(dir, w, r)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	sessions := Sessions{Store: store, Provider: "test", Answers: noAnswers{}, Client: clientFunc(func(ctx context.Context, req agent.TurnRequest, hooks agent.ClientHooks) error {
		calls++
		if err := hooks.Thread(ctx, "thread"); err != nil {
			return err
		}
		return hooks.FinalResponse(ctx, `{"decision":"approve","comment":"ok"}`)
	})}
	request := review.ReviewRequest{AttemptID: "attempt"}
	got, err := sessions.RunOrResume(ctx, "check", request)
	if err != nil || got.Text == "" {
		t.Fatalf("result %q: %v", got.Text, err)
	}
	reopened, err := runstore.OpenLocalFileRunStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sessions.Store = reopened
	got, err = sessions.RunOrResume(ctx, "check", request)
	if err != nil || got.Text == "" || calls != 1 {
		t.Fatalf("persisted result %+v calls %d: %v", got, calls, err)
	}
}

func TestParallelReviewsPersistSeparateQuestions(t *testing.T) {
	ctx := context.Background()
	w := &workflow.Workflow{ID: "w", ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}}, Outputs: map[identity.PortName]workflow.PortRef{"out": {StageID: "s", Port: "out"}}, StageDefinitions: map[identity.StageID]workflow.StageDefinition{"s": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}, Gates: map[identity.GateID]workflow.Gate{"first": {Type: workflow.GateTypeAgent, OutputPorts: []identity.PortName{"out"}, Config: workflow.GateConfig{PromptTemplate: "code-review"}}, "second": {Type: workflow.GateTypeAgent, OutputPorts: []identity.PortName{"out"}, Config: workflow.GateConfig{PromptTemplate: "code-review"}}}}}}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("r", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.StartAttempt(w, "s", "attempt"); err != nil {
		t.Fatal(err)
	}
	if err = r.SubmitOutputs(w, "s", "attempt", map[identity.PortName]artifact.Artifact{"out": {ID: "a", ArtifactSpecID: "doc"}}); err != nil {
		t.Fatal(err)
	}
	ids := map[identity.GateID]identity.GateCheckID{"first": "c1", "second": "c2"}
	if err = r.StartGateWave(w, "s", "attempt", "wave", ids); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if err = r.StartGateCheck(w, "s", "attempt", "wave", id); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	store, err := runstore.CreateLocalFileRunStore(dir, w, r)
	if err != nil {
		t.Fatal(err)
	}
	sessions := Sessions{Store: store, Provider: "test", Answers: noAnswers{}, Client: clientFunc(func(ctx context.Context, req agent.TurnRequest, hooks agent.ClientHooks) error {
		if err := hooks.Thread(ctx, "thread-"+req.Prompt); err != nil {
			return err
		}
		_, err := hooks.InvokeTool(ctx, agent.ToolCall{ID: "call", Name: "ask_human", Arguments: []byte(`{"question":"Continue?"}`)})
		return err
	})}
	errs := make(chan error, 2)
	for _, id := range ids {
		go func(id identity.GateCheckID) {
			result, err := sessions.RunOrResume(ctx, id, review.ReviewRequest{AttemptID: "attempt", Prompt: string(id)})
			if err == nil && !result.Pending {
				err = fmt.Errorf("expected pending")
			}
			errs <- err
		}(id)
	}
	for range ids {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := runstore.OpenLocalFileRunStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	first, ok := reopened.ReadReviewSession("c1")
	if !ok || first.Question == nil {
		t.Fatal("first question missing")
	}
	second, ok := reopened.ReadReviewSession("c2")
	if !ok || second.Question == nil {
		t.Fatal("second question missing")
	}
	if first.Question.ID == second.Question.ID || !reopened.IsOpenQuestion(first.Question.ID) || !reopened.IsOpenQuestion(second.Question.ID) || reopened.IsOpenGateQuestion(first.Question.ID) {
		t.Fatal("questions not isolated or classified")
	}
}
