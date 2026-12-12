// Package gatehuman persists and resolves questions from human gate checks.
package gatehuman

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"ai-workflow/internal/app"
	gatehuman "ai-workflow/internal/app/gates/human"
	"ai-workflow/internal/human"
	"ai-workflow/internal/infra/runstore"
)

type Questions struct {
	Store   *runstore.LocalFileRunStore
	Answers human.AnswerReader
}

func (q Questions) Ask(ctx context.Context, request gatehuman.Question) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var text strings.Builder
	fmt.Fprintf(&text, "%s\n", request.Prompt)
	for _, output := range request.Outputs {
		fmt.Fprintf(&text, "\n--- %s ---\n%s\n", output.Port, output.Content)
	}
	fmt.Fprint(&text, "\nAnswer as JSON: {\"decision\":\"approve\" or \"reject\",\"comment\":\"...\"}")
	id := string(request.CheckID)
	err := q.Store.AddGateQuestion(human.Question{ID: id, AttemptID: string(request.AttemptID), Text: text.String(), Choices: request.Choices})
	if err != nil {
		return "", fmt.Errorf("%w: %w", app.ErrGatePersistence, err)
	}
	return id, nil
}
func (q Questions) Wait(ctx context.Context, id string, duration time.Duration) (gatehuman.Answer, bool, error) {
	answer, found, err := human.Wait(ctx, q.Answers, id, duration, 0)
	if err != nil || !found {
		return gatehuman.Answer{}, found, err
	}
	verdict, err := ParseAnswer(answer.Text)
	return verdict, err == nil, err
}

func ParseAnswer(text string) (gatehuman.Answer, error) {
	var verdict gatehuman.Answer
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&verdict); err != nil {
		return verdict, fmt.Errorf("invalid gate answer: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return verdict, fmt.Errorf("invalid trailing gate answer")
	}
	if verdict.Decision != "approve" && verdict.Decision != "reject" {
		return verdict, fmt.Errorf("invalid gate decision %q", verdict.Decision)
	}
	return verdict, nil
}
