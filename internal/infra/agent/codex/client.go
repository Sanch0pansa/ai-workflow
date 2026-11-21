package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
)

const (
	maxMessageSizeBytes = 16 * 1024 * 1024
	writeTimeout        = 5 * time.Second
	shutdownGrace       = 2 * time.Second
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("RPC %d: %s", e.Code, e.Message)
}

type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

func (m message) isRequest() bool {
	return m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null"
}

type client struct {
	process  *exec.Cmd
	kill     context.CancelFunc
	stdin    *os.File
	stopping chan struct{}
	inbox    chan message
	readErr  error // set by the reader before closing inbox
	nextID   int
}

func startClient(ctx context.Context, codexBinaryPath, directory string) (*client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The session context may expire while the transport is still needed for turn/interrupt.
	processCtx, kill := context.WithCancel(context.WithoutCancel(ctx))
	cmd := exec.CommandContext(processCtx, codexBinaryPath, "app-server", "--listen", "stdio://")
	cmd.Dir = directory
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = shutdownGrace

	input, stdin, err := os.Pipe()
	if err != nil {
		kill()
		return nil, err
	}
	defer input.Close()
	cmd.Stdin = input

	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		kill()
		_ = stdin.Close()
		return nil, fmt.Errorf("start Codex App Server: %w", err)
	}

	c := &client{
		process: cmd, kill: kill, stdin: stdin,
		stopping: make(chan struct{}), inbox: make(chan message),
	}
	go c.read(stdout)
	return c, nil
}

func (c *client) close() {
	close(c.stopping)
	_ = c.stdin.Close()
	timer := time.AfterFunc(shutdownGrace, c.kill)
	_ = c.process.Wait()
	timer.Stop()
	c.kill()
}

func (c *client) read(stdout io.Reader) {
	defer close(c.inbox)
	reader := bufio.NewScanner(stdout)
	reader.Buffer(make([]byte, 64*1024), maxMessageSizeBytes)
	for reader.Scan() {
		if len(reader.Bytes()) == 0 {
			continue
		}
		var msg message
		if err := json.Unmarshal(reader.Bytes(), &msg); err != nil {
			c.readErr = fmt.Errorf("decode Codex JSON-RPC: %w", err)
			return
		}
		select {
		case c.inbox <- msg:
		case <-c.stopping:
			return
		}
	}
	if err := reader.Err(); err != nil {
		c.readErr = fmt.Errorf("read Codex stdout: %w", err)
		return
	}
	c.readErr = io.ErrUnexpectedEOF
}

func (c *client) send(msg any) error {
	if err := c.stdin.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	if err := json.NewEncoder(c.stdin).Encode(msg); err != nil {
		return fmt.Errorf("write Codex JSON-RPC: %w", err)
	}
	return nil
}

func (c *client) sendRequest(method string, params any) (string, error) {
	c.nextID++
	err := c.send(struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{
		ID: c.nextID, Method: method, Params: params,
	})
	return strconv.Itoa(c.nextID), err
}

func (c *client) reject(request message, code int, detail string) error {
	return c.send(message{ID: request.ID, Error: &rpcError{Code: code, Message: detail}})
}

func (c *client) callCodex(ctx context.Context, method string, params, result any, early *[]message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, err := c.sendRequest(method, params)
	if err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case msg, ok := <-c.inbox:
			if !ok {
				return fmt.Errorf("%s: %w", method, c.readErr)
			}
			if msg.Method == "" && string(msg.ID) == id {
				return decodeResponse(method, msg, result)
			}
			if err := c.handleEarlyMessage(method, msg, early); err != nil {
				return err
			}
		}
	}
}

func decodeResponse(method string, msg message, result any) error {
	if msg.Error != nil {
		return fmt.Errorf("%s: %w", method, msg.Error)
	}
	if result != nil {
		if err := json.Unmarshal(msg.Result, result); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
	}
	return nil
}

func (c *client) handleEarlyMessage(method string, msg message, early *[]message) error {
	if early != nil {
		if len(*early) == 256 {
			return fmt.Errorf("%s: too many messages before RPC response", method)
		}
		*early = append(*early, msg)
	} else if msg.isRequest() {
		return c.reject(msg, rpcMethodNotFound, "server request is unsupported during initialization")
	}
	return nil
}
