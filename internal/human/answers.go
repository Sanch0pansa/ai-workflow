// Package human provides the storage and waiting primitives for agent questions.
package human

import (
	"context"
	"errors"
	"time"
)

type Question struct {
	ID        string   `json:"id"`
	AttemptID string   `json:"attempt_id"`
	CheckID   string   `json:"check_id,omitempty"`
	Text      string   `json:"text"`
	Choices   []string `json:"choices,omitempty"`
}

type Answer struct {
	Text string `json:"text"`
}

var ErrAnswerConflict = errors.New("question already has a different answer")

type AnswerReader interface {
	Find(ctx context.Context, requestID string) (Answer, bool, error)
}

// Wait looks for an answer immediately and then polls until the limit expires.
// A nonpositive limit performs only the initial lookup.
func Wait(
	ctx context.Context,
	reader AnswerReader,
	requestID string,
	limit, poll time.Duration,
) (Answer, bool, error) {
	if err := ctx.Err(); err != nil {
		return Answer{}, false, err
	}
	if limit <= 0 {
		return reader.Find(ctx, requestID)
	}
	if poll <= 0 {
		poll = 100 * time.Millisecond
	}

	waitCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		answer, found, err := reader.Find(waitCtx, requestID)
		if ctx.Err() != nil {
			return Answer{}, false, ctx.Err()
		}
		if waitCtx.Err() != nil {
			return Answer{}, false, nil
		}
		if found || err != nil {
			return answer, found, err
		}

		select {
		case <-waitCtx.Done():
			return Answer{}, false, ctx.Err()
		case <-ticker.C:
			if waitCtx.Err() != nil {
				return Answer{}, false, ctx.Err()
			}
		}
	}
}
