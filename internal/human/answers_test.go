package human

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestFileAnswersSurviveReopening(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "answers")
	repo := FileAnswers{Directory: dir}
	const requestID = "attempt-1_question"

	if _, found, err := repo.Find(ctx, requestID); found || err != nil {
		t.Fatalf("missing answer: found=%v, err=%v", found, err)
	}
	answer := Answer{Text: "Только CSV"}
	if err := repo.Register(ctx, requestID, answer); err != nil {
		t.Fatal(err)
	}

	reopened := FileAnswers{Directory: dir}
	if err := reopened.Register(ctx, requestID, answer); err != nil {
		t.Fatalf("redeliver the same answer: %v", err)
	}
	for range 2 {
		actual, found, err := Wait(ctx, reopened, requestID, 0, 0)
		if actual != answer || !found || err != nil {
			t.Fatalf("read the registered answer: %v, found=%v, err=%v", actual, found, err)
		}
	}
}

func TestFileAnswersConcurrentRegistration(t *testing.T) {
	ctx := context.Background()
	repo := FileAnswers{Directory: t.TempDir()}
	type result struct {
		answer Answer
		err    error
	}
	finished := make(chan result, 2)
	start := make(chan struct{})
	for _, answer := range []Answer{{Text: "CSV"}, {Text: "JSON"}} {
		go func() {
			<-start
			finished <- result{answer, repo.Register(ctx, "q1", answer)}
		}()
	}
	close(start)

	winner, loser := <-finished, <-finished
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || !errors.Is(loser.err, ErrAnswerConflict) {
		t.Fatalf("expected exactly one accepted answer, got %v and %v", winner.err, loser.err)
	}
	actual, found, err := repo.Find(ctx, "q1")
	if actual != winner.answer || !found || err != nil {
		t.Fatalf("expected %v, got %v, found=%v, err=%v", winner.answer, actual, found, err)
	}
}

type answerLookup func(context.Context, string) (Answer, bool, error)

func (lookup answerLookup) Find(ctx context.Context, id string) (Answer, bool, error) {
	return lookup(ctx, id)
}

func TestWaitPollsForHumanAnswer(t *testing.T) {
	calls := 0
	expected := Answer{Text: "Continue"}
	reader := answerLookup(func(_ context.Context, id string) (Answer, bool, error) {
		if id != "q1" {
			t.Fatalf("unexpected request ID %q", id)
		}
		calls++
		if calls == 1 {
			return Answer{}, false, nil
		}
		return expected, true, nil
	})
	actual, found, err := Wait(context.Background(), reader, "q1", time.Second, time.Millisecond)
	if calls != 2 || actual != expected || !found || err != nil {
		t.Fatalf("calls=%d, answer=%v, found=%v, err=%v", calls, actual, found, err)
	}
}

func TestWaitSeparatesTimeoutAndCancellation(t *testing.T) {
	reader := answerLookup(func(ctx context.Context, _ string) (Answer, bool, error) {
		<-ctx.Done()
		return Answer{}, false, ctx.Err()
	})
	if _, found, err := Wait(context.Background(), reader, "q1", time.Millisecond, time.Millisecond); found || err != nil {
		t.Fatalf("wait limit: found=%v, err=%v", found, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, found, err := Wait(ctx, reader, "q1", time.Second, time.Millisecond); found || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled run: found=%v, err=%v", found, err)
	}
}
