package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ys-ll/uniterm/backend/log"
)

const stderrRingLimit = 4096

type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > stderrRingLimit {
		r.buf = append([]byte(nil), r.buf[len(r.buf)-stderrRingLimit:]...)
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(string(r.buf))
}

// UpdateHandler receives parsed session/update JSON params asynchronously.
type UpdateHandler func(params json.RawMessage)

// PermissionHandler handles server-to-client session/request_permission calls.
type PermissionHandler func(ctx context.Context, params json.RawMessage) permissionResponse

// Client manages one bidirectional JSON-RPC 2.0 stdio transport to an ACP agent.
type Client struct {
	w      io.WriteCloser
	r      *bufio.Reader
	closer func() error

	writeMu sync.Mutex

	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[int64]chan rpcMessage

	handlerMu sync.RWMutex
	onUpdate  UpdateHandler
	onPerm    PermissionHandler

	stderr *ringBuffer
	done   chan struct{}
	errMu  sync.Mutex
	eofErr error
	closed atomic.Bool
}

// StartProcess spawns an ACP stdio agent subprocess and begins its read loop.
func StartProcess(_ context.Context, cfg ClientConfig) (*Client, error) {
	cmdName := strings.TrimSpace(cfg.Command)
	if cmdName == "" {
		return nil, errors.New("acp: command is required")
	}
	cwd := strings.TrimSpace(cfg.Cwd)
	if cwd == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cwd = home
		} else {
			cwd = "."
		}
	}

	cmd := exec.Command(cmdName, cfg.Args...)
	cmd.Dir = cwd
	if len(cfg.Env) > 0 {
		env := os.Environ()
		for k, v := range cfg.Env {
			if k != "" {
				env = append(env, k+"="+v)
			}
		}
		cmd.Env = env
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("acp stdout pipe: %w", err)
	}
	stderrBuf := &ringBuffer{}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("acp start %q: %w", cmdName, err)
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	closer := func() error {
		_ = stdin.Close()
		select {
		case err := <-waitDone:
			return err
		case <-time.After(1500 * time.Millisecond):
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case err := <-waitDone:
				return err
			case <-time.After(500 * time.Millisecond):
				return nil
			}
		}
	}

	c := newClient(stdin, stdout, closer, stderrBuf)
	return c, nil
}

// NewClientFromStreams creates a Client over arbitrary streams (primarily for tests).
func NewClientFromStreams(w io.WriteCloser, r io.Reader, closer func() error) *Client {
	return newClient(w, r, closer, &ringBuffer{})
}

func newClient(w io.WriteCloser, r io.Reader, closer func() error, stderr *ringBuffer) *Client {
	c := &Client{
		w:       w,
		r:       bufio.NewReaderSize(r, 64*1024),
		closer:  closer,
		pending: make(map[int64]chan rpcMessage),
		stderr:  stderr,
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// SetHandlers installs callbacks for session/update and session/request_permission.
func (c *Client) SetHandlers(onUpdate UpdateHandler, onPerm PermissionHandler) {
	c.handlerMu.Lock()
	defer c.handlerMu.Unlock()
	c.onUpdate = onUpdate
	c.onPerm = onPerm
}

// Alive reports whether the transport read loop is still running.
func (c *Client) Alive() bool {
	if c.closed.Load() {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// Close terminates the transport and fails any pending RPC calls.
func (c *Client) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	var closeErr error
	if c.closer != nil {
		closeErr = c.closer()
	} else if c.w != nil {
		closeErr = c.w.Close()
	}
	c.failAllPending(errors.New("acp client closed"))
	return closeErr
}

// Call sends a JSON-RPC 2.0 request and waits for its matching response.
func (c *Client) Call(ctx context.Context, method string, params any, resultOut any) error {
	if !c.Alive() {
		return c.closeReason()
	}

	id := c.nextID.Add(1)
	ch := make(chan rpcMessage, 1)

	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	req := struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int64  `json:"id"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	}

	if err := c.writeFrame(req); err != nil {
		return err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return c.closeReason()
		}
		if resp.Error != nil {
			return fmt.Errorf("acp %s error (%d): %s", method, resp.Error.Code, resp.Error.Message)
		}
		if resultOut != nil && len(resp.Result) > 0 && string(bytes.TrimSpace(resp.Result)) != "null" {
			if err := json.Unmarshal(resp.Result, resultOut); err != nil {
				return fmt.Errorf("acp decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.closeReason()
	}
}

// Notify sends a one-way JSON-RPC 2.0 notification.
func (c *Client) Notify(method string, params any) error {
	if !c.Alive() {
		return c.closeReason()
	}
	note := struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params,omitempty"`
	}{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	return c.writeFrame(note)
}

func (c *Client) writeFrame(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.closed.Load() {
		return errors.New("acp client closed")
	}
	_, err = c.w.Write(b)
	return err
}

func (c *Client) readLoop() {
	defer close(c.done)
	for {
		line, err := c.r.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			c.handleLine(trimmed)
		}
		if err != nil {
			if err != io.EOF {
				c.setEOFError(fmt.Errorf("acp read error: %w", err))
			} else {
				c.setEOFError(errors.New("acp agent process exited"))
			}
			c.failAllPending(c.closeReason())
			return
		}
	}
}

func (c *Client) handleLine(line []byte) {
	var msg rpcMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}

	hasID := len(bytes.TrimSpace(msg.ID)) > 0 && string(bytes.TrimSpace(msg.ID)) != "null"
	hasMethod := msg.Method != ""

	switch {
	case hasMethod && hasID:
		// Dispatch server-to-client requests in a goroutine so the reader loop
		// keeps consuming session/update notifications and final responses.
		go c.dispatchServerRequest(msg)
	case hasMethod && !hasID:
		if msg.Method == "session/update" {
			c.handlerMu.RLock()
			fn := c.onUpdate
			c.handlerMu.RUnlock()
			if fn != nil {
				fn(msg.Params)
			}
		}
	case hasID && !hasMethod:
		var id int64
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			return
		}
		c.pendingMu.Lock()
		ch := c.pending[id]
		if ch != nil {
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
		if ch != nil {
			ch <- msg
			close(ch)
		}
	}
}

func (c *Client) dispatchServerRequest(msg rpcMessage) {
	log.Writef("[acp] incoming server request method=%q", msg.Method)
	if msg.Method == "session/request_permission" {
		c.handlerMu.RLock()
		fn := c.onPerm
		c.handlerMu.RUnlock()

		var resp permissionResponse
		if fn != nil {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				<-c.done
				cancel()
			}()
			resp = fn(ctx, msg.Params)
			cancel()
		} else {
			resp = permissionResponse{Outcome: permissionOutcome{Outcome: "cancelled"}}
		}
		_ = c.writeFrame(struct {
			JSONRPC string             `json:"jsonrpc"`
			ID      json.RawMessage    `json:"id"`
			Result  permissionResponse `json:"result"`
		}{
			JSONRPC: "2.0",
			ID:      msg.ID,
			Result:  resp,
		})
		return
	}

	_ = c.writeFrame(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *rpcError       `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      msg.ID,
		Error: &rpcError{
			Code:    -32601,
			Message: fmt.Sprintf("Method not found: %s", msg.Method),
		},
	})
}

func (c *Client) setEOFError(err error) {
	c.errMu.Lock()
	defer c.errMu.Unlock()
	if c.eofErr == nil {
		c.eofErr = err
	}
}

func (c *Client) closeReason() error {
	c.errMu.Lock()
	base := c.eofErr
	c.errMu.Unlock()
	if base == nil {
		base = errors.New("acp client closed")
	}
	if c.stderr != nil {
		if tail := c.stderr.String(); tail != "" {
			return fmt.Errorf("%w (%s)", base, tail)
		}
	}
	return base
}

func (c *Client) failAllPending(err error) {
	c.setEOFError(err)
	c.pendingMu.Lock()
	pending := c.pending
	c.pending = make(map[int64]chan rpcMessage)
	c.pendingMu.Unlock()
	for _, ch := range pending {
		close(ch)
	}
}

// Initialize performs the ACP initialize handshake.
func (c *Client) Initialize(ctx context.Context) (initializeResult, error) {
	params := map[string]any{
		"protocolVersion": ACPProtocolVersion,
		"clientCapabilities": map[string]any{
			"fs": map[string]bool{
				"readTextFile":  false,
				"writeTextFile": false,
			},
			"terminal": false,
		},
		"clientInfo": map[string]string{
			"name":    "opsbox",
			"version": "0.1.0",
		},
	}
	var out initializeResult
	err := c.Call(ctx, "initialize", params, &out)
	return out, err
}

// NewSession starts a new ACP conversation session.
func (c *Client) NewSession(ctx context.Context, cwd string, mcpServers []MCPServerConfig) (sessionNewResult, error) {
	resolvedCwd := strings.TrimSpace(cwd)
	if resolvedCwd == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			resolvedCwd = home
		} else if abs, err := filepath.Abs("."); err == nil {
			resolvedCwd = abs
		} else {
			resolvedCwd = "."
		}
	}
	if mcpServers == nil {
		mcpServers = []MCPServerConfig{}
	}
	params := map[string]any{
		"cwd":        resolvedCwd,
		"mcpServers": mcpServers,
	}
	var out sessionNewResult
	err := c.Call(ctx, "session/new", params, &out)
	return out, err
}

// SetConfigOption updates a session configuration option (ACP configOptions flow).
func (c *Client) SetConfigOption(ctx context.Context, sessionID, configID, value string) error {
	return c.Call(ctx, "session/set_config_option", map[string]string{
		"sessionId": sessionID,
		"configId":  configID,
		"value":     value,
	}, nil)
}

// SetModel switches the active model inside an open ACP session, falling back
// to session/set_config_option (used by agents such as OpenCode ACP).
func (c *Client) SetModel(ctx context.Context, sessionID, modelID string) error {
	err := c.Call(ctx, "session/set_model", map[string]string{
		"sessionId": sessionID,
		"modelId":   modelID,
	}, nil)
	if err == nil {
		return nil
	}
	if cfgErr := c.SetConfigOption(ctx, sessionID, "model", modelID); cfgErr == nil {
		return nil
	}
	return err
}

// Prompt executes one turn in an open ACP session.
func (c *Client) Prompt(ctx context.Context, sessionID string, blocks []map[string]any) (PromptResult, error) {
	var out PromptResult
	err := c.Call(ctx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    blocks,
	}, &out)
	if out.SessionID == "" {
		out.SessionID = sessionID
	}
	return out, err
}

// Cancel sends a session/cancel notification for the active turn.
func (c *Client) Cancel(sessionID string) error {
	return c.Notify("session/cancel", map[string]string{
		"sessionId": sessionID,
	})
}

// CloseSession closes a specific ACP session.
func (c *Client) CloseSession(ctx context.Context, sessionID string) error {
	if sessionID == "" {
		return nil
	}
	return c.Call(ctx, "session/close", map[string]string{
		"sessionId": sessionID,
	}, nil)
}
