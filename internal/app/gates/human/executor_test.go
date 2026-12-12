package human

import (
	"context"
	"testing"
	"time"

	"ai-workflow/internal/app"
	"ai-workflow/internal/domain/artifact"
	"ai-workflow/internal/domain/run"
)

type questionsStub struct {
	calls int
	found bool
}

func (s *questionsStub) Ask(_ context.Context, q Question) (string, error) {
	s.calls++
	if len(q.Outputs) != 1 || q.Outputs[0].Content != "content" {
		panic("missing output")
	}
	return "check", nil
}
func (s *questionsStub) Wait(_ context.Context, id string, _ time.Duration) (Answer, bool, error) {
	if id != "check" {
		panic("wrong continuation")
	}
	return Answer{Decision: "reject", Comment: "fix"}, s.found, nil
}

type artifactReader struct{}

func (artifactReader) ReadGateArtifact(context.Context, artifact.Artifact) ([]byte, error) {
	return []byte("content"), nil
}
func TestPendingQuestionIsResumed(t *testing.T) {
	questions := &questionsStub{}
	executor := Executor{Questions: questions, Artifacts: artifactReader{}}
	request := app.GateRequest{Outputs: []app.GateOutput{{}}}
	pending, err := executor.Execute(context.Background(), request)
	if err != nil || pending.Status != run.GateStatusPending || pending.Continuation != "check" {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	questions.found = true
	request.Continuation = pending.Continuation
	result, err := executor.Execute(context.Background(), request)
	if err != nil || result.Status != run.GateStatusRejected || result.Content != "fix" || questions.calls != 1 {
		t.Fatalf("result=%+v calls=%d err=%v", result, questions.calls, err)
	}
}
