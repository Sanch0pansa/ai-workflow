package sessionstore

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ai-workflow/internal/agent"
	"ai-workflow/internal/app"
	"ai-workflow/internal/app/agentstage"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/identity"
	"ai-workflow/internal/domain/run"
	"ai-workflow/internal/domain/workflow"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/runstore"
	"ai-workflow/internal/infra/workspace"
)

type testHooks struct {
	Thread   func(context.Context, string) error
	AskHuman func(context.Context, agent.Question) (string, error)
}
type runnerFunc func(context.Context, agent.TurnRequest, testHooks) error

func (f runnerFunc) RunTurn(ctx context.Context, req agent.TurnRequest, hooks agent.ClientHooks) error {
	return f(ctx, req, testHooks{Thread: hooks.Thread, AskHuman: func(ctx context.Context, q agent.Question) (string, error) {
		args, err := json.Marshal(map[string]any{"question": q.Text, "choices": q.Choices})
		if err != nil {
			return "", err
		}
		return hooks.InvokeTool(ctx, agent.ToolCall{ID: q.CallID, Name: "ask_human", Arguments: args})
	}})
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
			"draft": {InputDir: "inbox", Outputs: map[identity.PortName]identity.ArtifactSpecID{"draft": "doc"}},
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
	store, err := runstore.CreateLocalFileRunStore(dir, w, r)
	if err != nil {
		t.Fatal(err)
	}
	answers := human.FileAnswers{Directory: filepath.Join(dir, "answers")}
	workspace := &workspace.LocalFileWorkspaceManager{Store: store}
	executor := &agentstage.AgentStageExecutor{
		Sessions: &LocalFileSessionStoreFactory{Store: store}, Provider: "codex", Answers: answers,
		Client: runnerFunc(func(ctx context.Context, req agent.TurnRequest, hooks testHooks) error {
			assertManifestPrompt(t, req, "inbox")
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
	service := app.NewExecuteCurrentStage(store, store, workspace, workspace, executor, nil)
	if err := service.Execute(ctx, w.ID, r.ID); !errors.Is(err, app.ErrStageWaiting) {
		t.Fatalf("expected waiting, got %v", err)
	}

	reopened, err := runstore.OpenLocalFileRunStore(dir)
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
	workspace.Store = reopened
	executor.Sessions = &LocalFileSessionStoreFactory{Store: reopened}
	executor.Client = runnerFunc(func(ctx context.Context, req agent.TurnRequest, hooks testHooks) error {
		switch req.ThreadID {
		case "draft-thread":
			assertManifestPrompt(t, req, "inbox")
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
			assertManifestPrompt(t, req, ".stage_input")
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
	service = app.NewExecuteCurrentStage(reopened, reopened, workspace, workspace, executor, nil)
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

func assertManifestPrompt(t *testing.T, req agent.TurnRequest, inputDir string) {
	t.Helper()
	manifestPath := filepath.Join(inputDir, filepath.Base(req.Directory), "manifest.json")
	if !strings.Contains(req.Prompt, manifestPath) {
		t.Fatalf("prompt does not contain manifest path %q: %s", manifestPath, req.Prompt)
	}
	if _, err := os.Stat(filepath.Join(req.Directory, manifestPath)); err != nil {
		t.Fatalf("prompt points to missing manifest: %v", err)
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
	store, err := runstore.CreateLocalFileRunStore(dir, w, r)
	if err != nil {
		t.Fatal(err)
	}
	active := runstore.ActiveAttempt{AttemptID: "attempt"}
	sessions := &LocalFileSessionStore{store: store, active: active, provider: "codex"}
	session, _, err := sessions.LoadSession(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	session.State, session.ToolCallID, session.QuestionID = agent.SessionWaiting, "call", "question"
	question := &agent.Question{ID: "question", CallID: "call", Text: "Continue?"}
	if err := sessions.SaveSession(context.Background(), session, question); err != nil {
		t.Fatal(err)
	}
	reopened, err := runstore.OpenLocalFileRunStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	restored := &LocalFileSessionStore{store: reopened, active: func() runstore.ActiveAttempt {
		a, _ := reopened.AttemptState(run.StageAttempt{ID: "attempt"})
		return a
	}(), provider: "codex"}
	gotSession, gotQuestion, err := restored.LoadSession(context.Background())
	if err != nil || gotSession.ToolCallID != "call" || gotQuestion == nil || gotQuestion.ID != "question" {
		t.Fatalf("restored session = %+v question = %+v err = %v", gotSession, gotQuestion, err)
	}
}

func TestSessionUsesConfiguredProviderAndRejectsMismatch(t *testing.T) {
	store := &runstore.LocalFileRunStore{}
	sessions := &LocalFileSessionStore{store: store, active: runstore.ActiveAttempt{AttemptID: "attempt"}, provider: "other-provider"}
	session, _, err := sessions.LoadSession(context.Background())
	if err != nil || session.Provider != "other-provider" {
		t.Fatalf("session = %+v, error = %v", session, err)
	}
	sessions.active.Session = session
	sessions.provider = "codex"
	if _, _, err := sessions.LoadSession(context.Background()); err == nil {
		t.Fatal("accepted different provider for saved session")
	}
}
