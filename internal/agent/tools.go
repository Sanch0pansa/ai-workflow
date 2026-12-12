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

func prepareClientHooks(state *sessionRuntime, registerActivity func(Activity)) (ClientHooks, error) {
	var definition ToolDefinition
	if err := json.Unmarshal(askHumanDefinitionJSON, &definition); err != nil {
		return ClientHooks{}, fmt.Errorf("decode ask_human definition: %w", err)
	}
	hooks := ClientHooks{
		Thread: state.setThread, FinalResponse: state.setFinalResponse, Activity: registerActivity, ToolDelivered: state.toolDelivered,
		Tools:      []ToolDefinition{definition},
		InvokeTool: func(ctx context.Context, call ToolCall) (string, error) { return invokeTool(ctx, call, state.askHuman) },
	}
	return hooks, nil
}

func invokeTool(ctx context.Context, call ToolCall, handler func(context.Context, Question) (string, error)) (string, error) {
	switch call.Name {
	case "ask_human":
		return askHuman(ctx, call, handler)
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
