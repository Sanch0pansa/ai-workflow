package codex

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"ai-workflow/internal/agent"
)

type toolAnswer struct {
	id     json.RawMessage
	callID string
	text   string
	err    error
}

func (c *client) handleToolCall(
	ctx context.Context, turn turnRef, hooks agent.ClientHooks, msg message,
	answers chan<- toolAnswer, waiting bool, tools *sync.WaitGroup,
) (bool, error) {
	if msg.Method != methodToolCall {
		return waiting, c.reject(msg, rpcMethodNotFound, "server request is unsupported")
	}
	var call toolCall
	if err := json.Unmarshal(msg.Params, &call); err != nil || call.turnRef != turn || call.CallID == "" {
		return waiting, c.reject(msg, rpcInvalidParams, "invalid tool call")
	}
	if call.Namespace != "" || !hasTool(hooks.Tools, call.Tool) || hooks.InvokeTool == nil {
		return waiting, c.reject(msg, rpcMethodNotFound, "tool is unsupported")
	}
	if waiting {
		return waiting, c.reject(msg, rpcServerError, "another tool call is pending")
	}
	tools.Go(func() {
		result, err := hooks.InvokeTool(ctx, agent.ToolCall{ID: call.CallID, Name: call.Tool, Arguments: call.Arguments})
		select {
		case answers <- toolAnswer{id: msg.ID, callID: call.CallID, text: result, err: err}:
		case <-ctx.Done():
		}
	})
	return true, nil
}

func hasTool(definitions []agent.ToolDefinition, name string) bool {
	for _, definition := range definitions {
		if definition.Name == name {
			return true
		}
	}
	return false
}

func (c *client) sendToolAnswer(answer toolAnswer) error {
	result, err := json.Marshal(struct {
		Success      bool                `json:"success"`
		ContentItems []map[string]string `json:"contentItems"`
	}{
		Success:      true,
		ContentItems: []map[string]string{{"type": "inputText", "text": answer.text}},
	})
	if err != nil {
		return err
	}
	return c.send(message{ID: answer.id, Result: result})
}

func reportActivity(turn turnRef, hooks agent.ClientHooks, msg message) {
	if hooks.Activity == nil {
		return
	}
	if !isActivityMethod(msg.Method) {
		return
	}

	var event activityEvent
	if err := json.Unmarshal(msg.Params, &event); err != nil || event.turnRef != turn {
		return
	}
	switch {
	case msg.Method == methodError:
		activity(hooks, "error", event.Error.Message)
	case msg.Method == methodItemStarted && event.Item.Type == itemCommandExecution:
		activity(hooks, "command", event.Item.Command)
	case msg.Method == methodItemCompleted && event.Item.Type == itemAgentMessage:
		activity(hooks, "message", event.Item.Text)
	case msg.Method == methodItemCompleted && event.Item.Type == itemFileChange:
		paths := make([]string, 0, len(event.Item.Changes))
		for _, change := range event.Item.Changes {
			if change.Path != "" {
				paths = append(paths, change.Path)
			}
		}
		activity(hooks, "file_change", strings.Join(paths, ", "))
	}
}

func activity(hooks agent.ClientHooks, kind, text string) {
	if hooks.Activity != nil && text != "" {
		hooks.Activity(agent.Activity{Kind: kind, Text: text})
	}
}

type toolCall struct {
	turnRef
	CallID    string          `json:"callId"`
	Namespace string          `json:"namespace"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

type activityEvent struct {
	turnRef
	Item struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Phase   string `json:"phase"`
		Command string `json:"command"`
		Changes []struct {
			Path string `json:"path"`
		} `json:"changes"`
	} `json:"item"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

func isActivityMethod(method string) bool {
	return method == methodItemStarted || method == methodItemCompleted || method == methodError
}

// reportFinalResponse delivers only provider-marked final messages through the
// durable response contract, independently of best-effort activity display.
func reportFinalResponse(ctx context.Context, turn turnRef, hooks agent.ClientHooks, msg message) error {
	if hooks.FinalResponse == nil || msg.Method != methodItemCompleted {
		return nil
	}
	var event activityEvent
	if err := json.Unmarshal(msg.Params, &event); err != nil {
		return err
	}
	if event.turnRef != turn || event.Item.Type != itemAgentMessage || event.Item.Phase != "final_answer" {
		return nil
	}
	return hooks.FinalResponse(ctx, event.Item.Text)
}
