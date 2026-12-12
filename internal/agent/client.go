package agent

import (
	"context"
	"encoding/json"
)

// Client is the provider-independent transport for a single agent turn.
// A provider that cannot restore an interrupted tool call resumes its session
// with a new turn; callers must include the answer in that turn's prompt.
type Client interface {
	RunTurn(context.Context, TurnRequest, ClientHooks) error
}

type TurnRequest struct {
	Directory string
	Prompt    string
	ThreadID  string
}

type ToolDefinition struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type ToolCall struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

type ClientHooks struct {
	Thread        func(context.Context, string) error
	FinalResponse func(context.Context, string) error
	Activity      func(Activity)
	ToolDelivered func(context.Context, string) error
	Tools         []ToolDefinition
	InvokeTool    func(context.Context, ToolCall) (string, error)
}
