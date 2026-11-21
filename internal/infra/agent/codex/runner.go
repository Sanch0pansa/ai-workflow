// Package codex runs a stage through the Codex App Server stdio protocol.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ai-workflow/internal/agent"
)

const interruptGrace = 5 * time.Second

type Runner struct {
	codexBinaryPath string
}

var _ agent.Runner = (*Runner)(nil)
var _ agent.Client = (*Runner)(nil)

func New(codexBinaryPath string) *Runner {
	if codexBinaryPath == "" {
		codexBinaryPath = "codex"
	}
	return &Runner{codexBinaryPath: codexBinaryPath}
}

func (r *Runner) Run(ctx context.Context, req agent.Request, hooks agent.Hooks) error {
	return agent.New(r).Run(ctx, req, hooks)
}

func (r *Runner) RunClient(ctx context.Context, req agent.Request, hooks agent.ClientHooks) error {
	cwd, binary, err := r.resolvePaths(req.Directory)
	if err != nil {
		return err
	}
	c, err := startClient(ctx, binary, cwd)
	if err != nil {
		return err
	}
	defer c.close()

	if err := c.initialize(ctx); err != nil {
		return err
	}

	threadID, err := c.openThread(ctx, cwd, req.ThreadID, hooks.Tools)
	if err != nil {
		return err
	}
	if hooks.Thread != nil {
		if err := hooks.Thread(ctx, threadID); err != nil {
			return fmt.Errorf("save Codex thread: %w", err)
		}
	}

	turn, early, err := c.startTurn(ctx, threadID, req.Prompt)
	if err != nil {
		return err
	}
	return c.runTurn(ctx, turn, hooks, early)
}

func (c *client) openThread(ctx context.Context, cwd, existingID string, definitions []agent.ToolDefinition) (string, error) {
	params := map[string]any{
		"cwd":            cwd,
		"approvalPolicy": "never",
		"sandbox":        "workspace-write",
	}
	method := methodThreadStart
	if existingID != "" {
		method = methodThreadResume
		params["threadId"] = existingID
		params["excludeTurns"] = true
	} else if len(definitions) > 0 {
		params["dynamicTools"] = definitions
	}
	var result struct {
		Thread struct{ ID string } `json:"thread"`
	}
	if err := c.callCodex(ctx, method, params, &result, nil); err != nil {
		return "", err
	}
	if result.Thread.ID == "" || (existingID != "" && result.Thread.ID != existingID) {
		return "", fmt.Errorf("%s: unexpected Codex thread ID %q", method, result.Thread.ID)
	}
	return result.Thread.ID, nil
}

type turnRef struct {
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type completedTurn struct {
	ThreadID string `json:"threadId"`
	Turn     struct {
		ID     string     `json:"id"`
		Status turnStatus `json:"status"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	} `json:"turn"`
}

func (c *client) runTurn(ctx context.Context, turn turnRef, hooks agent.ClientHooks, early []message) error {
	toolCtx, toolCtxCancel := context.WithCancel(ctx)
	var tools sync.WaitGroup
	defer func() {
		toolCtxCancel()
		tools.Wait()
	}()
	answers := make(chan toolAnswer, 1)
	var waiting bool
	for {
		if err := ctx.Err(); err != nil {
			toolCtxCancel()
			c.interrupt(turn, hooks)
			return err
		}

		var msg message
		if len(early) > 0 {
			msg, early = early[0], early[1:]
		} else {
			select {
			case <-ctx.Done():
				toolCtxCancel()
				c.interrupt(turn, hooks)
				return ctx.Err()
			case answer := <-answers:
				waiting = false
				if answer.err != nil {
					c.interrupt(turn, hooks)
					return answer.err
				}
				if err := c.sendToolAnswer(answer); err != nil {
					return err
				}
				if hooks.ToolDelivered != nil {
					if err := hooks.ToolDelivered(ctx, answer.callID); err != nil {
						return fmt.Errorf("save tool delivery: %w", err)
					}
				}
				continue
			case next, ok := <-c.inbox:
				if !ok {
					return fmt.Errorf("Codex disconnected before turn/completed: %w", c.readErr)
				}
				msg = next
			}
		}

		done, err := c.handleTurnMessage(toolCtx, turn, hooks, msg, answers, &waiting, &tools)
		if done || err != nil {
			return err
		}
	}
}

func (done completedTurn) result() error {
	switch done.Turn.Status {
	case turnCompleted:
		return nil
	case turnFailed:
		if done.Turn.Error != nil {
			return fmt.Errorf("Codex turn failed: %s", done.Turn.Error.Message)
		}
		return errors.New("Codex turn failed")
	case turnInterrupted:
		return errors.New("Codex interrupted the turn")
	default:
		return fmt.Errorf("unexpected Codex terminal turn status %q", done.Turn.Status)
	}
}

func (c *client) interrupt(turn turnRef, hooks agent.ClientHooks) {
	// On timeout close() shuts down the owned subprocess before Run returns.
	id, err := c.sendRequest(methodTurnInterrupt, turn)
	if err != nil {
		activity(hooks, "error", err.Error())
		return
	}
	timer := time.NewTimer(interruptGrace)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			activity(hooks, "error", "Codex did not finish the turn after interruption")
			return
		case msg, ok := <-c.inbox:
			if !ok {
				return
			}
			switch {
			case msg.Method == "" && string(msg.ID) == id && msg.Error != nil:
				activity(hooks, "error", msg.Error.Error())
				return
			case msg.Method == methodTurnCompleted:
				var done completedTurn
				if json.Unmarshal(msg.Params, &done) == nil &&
					done.ThreadID == turn.ThreadID && done.Turn.ID == turn.TurnID {
					return
				}
			case msg.isRequest():
				if err := c.reject(msg, rpcServerError, "turn is stopping"); err != nil {
					return
				}
			}
		}
	}
}

func initializeConfig() map[string]any {
	return map[string]any{
		"clientInfo": map[string]string{
			"name":    "ai_workflow",
			"version": "0.1.0",
		},
		"capabilities": map[string]any{
			"experimentalApi": true,
			"optOutNotificationMethods": []string{
				"item/agentMessage/delta",
				"item/commandExecution/outputDelta",
			},
		},
	}
}

type turnStatus string

const (
	turnCompleted   turnStatus = "completed"
	turnFailed      turnStatus = "failed"
	turnInterrupted turnStatus = "interrupted"
)

func (r *Runner) resolvePaths(directory string) (string, string, error) {
	cwd, err := filepath.Abs(directory)
	if err != nil {
		return "", "", fmt.Errorf("resolve Codex workspace: %w", err)
	}
	binary := r.codexBinaryPath
	if strings.ContainsRune(binary, filepath.Separator) {
		binary, err = filepath.Abs(binary)
		if err != nil {
			return "", "", fmt.Errorf("resolve Codex executable: %w", err)
		}
	}
	return cwd, binary, nil
}

func (c *client) initialize(ctx context.Context) error {
	if err := c.callCodex(ctx, methodInitialize, initializeConfig(), nil, nil); err != nil {
		return err
	}
	return c.send(message{Method: methodInitialized})
}

func (c *client) startTurn(ctx context.Context, threadID, prompt string) (turnRef, []message, error) {
	var early []message
	var started struct {
		Turn struct{ ID string } `json:"turn"`
	}
	params := map[string]any{
		"threadId": threadID,
		"input":    []map[string]string{{"type": "text", "text": prompt}},
	}
	if err := c.callCodex(ctx, methodTurnStart, params, &started, &early); err != nil {
		return turnRef{}, nil, err
	}
	if started.Turn.ID == "" {
		return turnRef{}, nil, errors.New("turn/start: Codex returned an empty turn ID")
	}
	return turnRef{ThreadID: threadID, TurnID: started.Turn.ID}, early, nil
}

func (c *client) handleTurnMessage(toolCtx context.Context, turn turnRef, hooks agent.ClientHooks, msg message, answers chan<- toolAnswer, waiting *bool, tools *sync.WaitGroup) (bool, error) {
	switch {
	case msg.isRequest():
		var err error
		*waiting, err = c.handleToolCall(toolCtx, turn, hooks, msg, answers, *waiting, tools)
		if err != nil {
			return false, err
		}
	case msg.Method == methodTurnCompleted:
		var done completedTurn
		if err := json.Unmarshal(msg.Params, &done); err != nil {
			return false, fmt.Errorf("decode turn/completed: %w", err)
		}
		if done.ThreadID == turn.ThreadID && done.Turn.ID == turn.TurnID {
			return true, done.result()
		}
	default:
		reportActivity(turn, hooks, msg)
	}
	return false, nil
}
