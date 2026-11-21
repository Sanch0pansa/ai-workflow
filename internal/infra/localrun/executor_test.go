package localrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
	"ai-workflow/internal/human"
)

type runnerFunc func(context.Context, agent.Request, agent.Hooks) error

func (f runnerFunc) Run(ctx context.Context, req agent.Request, hooks agent.Hooks) error {
	return f(ctx, req, hooks)
}

func TestResumeRestoresAttemptAndRunsNextStage(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	w := &workflow.Workflow{
		ID: "example",
		ArtifactSpecs: map[identity.ArtifactSpecID]artifact.ArtifactSpec{
			"doc": {Type: artifact.ArtifactTypeMD},
		},
		StageDefinitions: map[identity.StageID]workflow.StageDefinition{
			"draft": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"draft": "doc"}},
			"review": {
				Inputs:  map[identity.PortName]identity.ArtifactSpecID{"draft": "doc"},
				Outputs: map[identity.PortName]identity.ArtifactSpecID{"result": "doc"},
			},
		},
		Outputs: map[identity.PortName]workflow.PortRef{"result": {StageID: "review", Port: "result"}},
		Bindings: []workflow.Binding{
			{From: workflow.PortRef{StageID: "draft", Port: "draft"}, To: workflow.PortRef{StageID: "review", Port: "draft"}},
		},
	}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("run", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := Create(dir, w, r)
	if err != nil {
		t.Fatal(err)
	}
	answers := human.FileAnswers{Directory: filepath.Join(dir, "answers")}
	executor := &StageExecutor{
		Store: store, Answers: answers,
		Runner: runnerFunc(func(ctx context.Context, req agent.Request, hooks agent.Hooks) error {
			if req.ThreadID != "" {
				t.Fatalf("initial thread ID: %q", req.ThreadID)
			}
			if err := hooks.Thread(ctx, "draft-thread"); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(req.Directory, "outputs", "draft.md"), []byte("unfinished"), 0o600); err != nil {
				return err
			}
			_, err := hooks.AskHuman(ctx, agent.Question{CallID: "call-1", Text: "Which format?", Choices: []string{"CSV"}})
			return err
		}),
	}
	service := app.NewExecuteCurrentStage(store, store, executor, nil)
	service.ConfigureWorkspace(executor, executor, executor)
	if err := service.Execute(ctx, w.ID, r.ID); !errors.Is(err, app.ErrStageWaiting) {
		t.Fatalf("expected waiting, got %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	question := reopened.PendingQuestion()
	if question == nil {
		t.Fatal("question was not saved")
	}
	if err := answers.Register(ctx, question.ID, human.Answer{Text: "CSV"}); err != nil {
		t.Fatal(err)
	}
	executor.Store = reopened
	executor.Runner = runnerFunc(func(ctx context.Context, req agent.Request, hooks agent.Hooks) error {
		switch req.ThreadID {
		case "draft-thread":
			if filepath.Base(req.Directory) != question.AttemptID || !strings.Contains(req.Prompt, "Ответ пользователя: CSV") {
				t.Fatalf("resume used wrong attempt or prompt: %+v", req)
			}
			path := filepath.Join(req.Directory, "outputs", "draft.md")
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "unfinished" {
				t.Fatalf("draft was lost: %q, %v", data, err)
			}
			return os.WriteFile(path, []byte("draft with CSV"), 0o600)
		case "":
			data, err := os.ReadFile(filepath.Join(req.Directory, ".stage_input", filepath.Base(req.Directory), "inputs", "draft.md"))
			if err != nil || string(data) != "draft with CSV" {
				t.Fatalf("downstream input: %q, %v", data, err)
			}
			return os.WriteFile(filepath.Join(req.Directory, "outputs", "result.md"), []byte("reviewed"), 0o600)
		default:
			t.Fatalf("unexpected thread %q", req.ThreadID)
			return nil
		}
	})
	service = app.NewExecuteCurrentStage(reopened, reopened, executor, nil)
	service.ConfigureWorkspace(executor, executor, executor)
	if err := service.Execute(ctx, w.ID, r.ID); err != nil {
		t.Fatal(err)
	}
	saved, err := reopened.ReadRun(r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Status != run.RunStatusCompleted || len(saved.StageRuns["draft"].Attempts) != 1 ||
		saved.Artifacts[saved.Outputs["result"]].Content != "reviewed" || reopened.PendingQuestion() != nil {
		t.Fatalf("unexpected saved run: %+v", saved)
	}
}

func TestQuestionIdentitySurvivesReopen(t *testing.T) {
	w := &workflow.Workflow{
		ID:               "questions",
		ArtifactSpecs:    map[identity.ArtifactSpecID]artifact.ArtifactSpec{"doc": {Type: artifact.ArtifactTypeMD}},
		StageDefinitions: map[identity.StageID]workflow.StageDefinition{"stage": {Outputs: map[identity.PortName]identity.ArtifactSpecID{"out": "doc"}}},
		Outputs:          map[identity.PortName]workflow.PortRef{"out": {StageID: "stage", Port: "out"}},
	}
	w.AssignIDs()
	r, err := run.NewWorkflowRun("run", w, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	store, err := Create(dir, w, r)
	if err != nil {
		t.Fatal(err)
	}
	active := activeAttempt{AttemptID: "attempt"}
	sessions := &sessionStore{store: store, active: active}
	session, _, err := sessions.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	session.State, session.ToolCallID, session.QuestionID = agent.SessionWaiting, "call", "question"
	question := &agent.Question{ID: "question", CallID: "call", Text: "Continue?"}
	if err := sessions.SaveSession(context.Background(), session, question); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored := &sessionStore{store: reopened, active: *reopened.state.Active}
	gotSession, gotQuestion, err := restored.LoadSession(context.Background())
	if err != nil || gotSession.ToolCallID != "call" || gotQuestion == nil || gotQuestion.ID != "question" {
		t.Fatalf("restored session = %+v question = %+v err = %v", gotSession, gotQuestion, err)
	}
}
