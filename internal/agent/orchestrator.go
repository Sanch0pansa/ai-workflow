package agent

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

//go:embed tools/ask_human.json
var askHumanDefinitionJSON []byte

// Agent selects tools and translates provider-independent calls into handlers.
type Agent struct{ client Client }

func New(client Client) *Agent { return &Agent{client: client} }

func (a *Agent) Run(ctx context.Context, request Request, hooks Hooks) error {
	clientHooks := ClientHooks{Thread: hooks.Thread, Activity: hooks.Activity, ToolDelivered: hooks.ToolDelivered}
	if hooks.AskHuman != nil {
		var definition ToolDefinition
		if err := json.Unmarshal(askHumanDefinitionJSON, &definition); err != nil {
			return fmt.Errorf("decode ask_human definition: %w", err)
		}
		clientHooks.Tools = []ToolDefinition{definition}
		clientHooks.InvokeTool = func(ctx context.Context, call ToolCall) (string, error) {
			return invokeTool(ctx, call, hooks)
		}
	}
	return a.client.RunClient(ctx, request, clientHooks)
}

func invokeTool(ctx context.Context, call ToolCall, hooks Hooks) (string, error) {
	switch call.Name {
	case "ask_human":
		return askHuman(ctx, call, hooks.AskHuman)
	default:
		return "", fmt.Errorf("unsupported tool %q", call.Name)
	}
}

func askHuman(ctx context.Context, call ToolCall, handler func(context.Context, Question) (string, error)) (string, error) {
	if handler == nil {
		return "", fmt.Errorf("ask_human is unavailable")
	}
	var args struct {
		Question string   `json:"question"`
		Choices  []string `json:"choices"`
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return "", fmt.Errorf("decode ask_human arguments: %w", err)
	}
	args.Question = strings.TrimSpace(args.Question)
	if args.Question == "" {
		return "", fmt.Errorf("ask_human question is empty")
	}
	return handler(ctx, Question{CallID: call.ID, Text: args.Question, Choices: args.Choices})
}
