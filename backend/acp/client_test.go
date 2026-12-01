package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestClientInitializeNewSessionPromptAndPermission(t *testing.T) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	client := NewClientFromStreams(c2sW, s2cR, func() error {
		_ = c2sW.Close()
		_ = s2cR.Close()
		return nil
	})
	defer client.Close()

	var updates []UpdateEvent
	client.SetHandlers(
		func(raw json.RawMessage) {
			var p sessionUpdateParams
			if err := json.Unmarshal(raw, &p); err == nil {
				if ev, ok := parseSessionUpdate(p.Update, "chat-1", "turn-1"); ok {
					updates = append(updates, ev)
				}
			}
		},
		func(_ context.Context, raw json.RawMessage) permissionResponse {
			var p permissionRequestParams
			if err := json.Unmarshal(raw, &p); err != nil || len(p.Options) == 0 {
				return permissionResponse{Outcome: permissionOutcome{Outcome: "cancelled"}}
			}
			return permissionResponse{
				Outcome: permissionOutcome{
					Outcome:  "selected",
					OptionID: p.Options[0].OptionID,
				},
			}
		},
	)

	serverErrCh := make(chan error, 1)
	go func() {
		defer s2cW.Close()
		defer c2sR.Close()
		r := bufio.NewReaderSize(c2sR, 256*1024)
		send := func(v any) error {
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			b = append(b, '\n')
			_, err = s2cW.Write(b)
			return err
		}

		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				serverErrCh <- nil
				return
			}
			var msg rpcMessage
			if err := json.Unmarshal(line, &msg); err != nil {
				serverErrCh <- err
				return
			}
			switch msg.Method {
			case "initialize":
				if err := send(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(msg.ID),
					"result": map[string]any{
						"protocolVersion": 1,
						"agentInfo":       map[string]string{"name": "FakeACP", "version": "1.0.0"},
					},
				}); err != nil {
					serverErrCh <- err
					return
				}
			case "session/new":
				var params struct {
					Cwd        string            `json:"cwd"`
					MCPServers []MCPServerConfig `json:"mcpServers"`
				}
				_ = json.Unmarshal(msg.Params, &params)
				if params.MCPServers == nil {
					t.Errorf("mcpServers must serialize as [], got nil")
				}
				if err := send(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(msg.ID),
					"result": map[string]any{
						"sessionId": "sid-1",
						"models": map[string]any{
							"currentModelId": "model-a",
							"availableModels": []map[string]string{
								{"modelId": "model-a", "name": "Model A"},
								{"modelId": "model-b", "name": "Model B"},
							},
						},
					},
				}); err != nil {
					serverErrCh <- err
					return
				}
			case "session/prompt":
				_ = send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sid-1",
						"update": map[string]any{
							"sessionUpdate": "agent_thought_chunk",
							"content":       map[string]any{"type": "text", "text": "thinking..."},
						},
					},
				})
				// Large (>128 KB) text chunk to verify large-frame handling.
				bigChunk := strings.Repeat("A", 140*1024)
				_ = send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sid-1",
						"update": map[string]any{
							"sessionUpdate": "agent_message_chunk",
							"content":       map[string]any{"type": "text", "text": bigChunk},
						},
					},
				})
				// Server-to-client permission request while prompt is in flight.
				_ = send(map[string]any{
					"jsonrpc": "2.0",
					"id":      99,
					"method":  "session/request_permission",
					"params": map[string]any{
						"sessionId": "sid-1",
						"toolCall": map[string]any{
							"toolCallId": "tc-1",
							"title":      "Run ls",
							"kind":       "execute",
							"rawInput":   map[string]any{"command": "ls -la"},
						},
						"options": []map[string]string{
							{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
						},
					},
				})
				// Wait for client's permission response.
				permLine, err := r.ReadBytes('\n')
				if err != nil {
					serverErrCh <- err
					return
				}
				var permResp struct {
					ID     int64              `json:"id"`
					Result permissionResponse `json:"result"`
				}
				if err := json.Unmarshal(permLine, &permResp); err != nil {
					serverErrCh <- err
					return
				}
				if permResp.ID != 99 || permResp.Result.Outcome.Outcome != "selected" || permResp.Result.Outcome.OptionID != "allow_once" {
					t.Errorf("unexpected permission response: %+v", permResp)
				}
				_ = send(map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": "sid-1",
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "tc-1",
							"status":        "completed",
							"rawOutput":     "file1\nfile2",
						},
					},
				})
				_ = send(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(msg.ID),
					"result": map[string]any{
						"stopReason": "end_turn",
					},
				})
			case "session/close":
				_ = send(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(msg.ID),
					"result":  map[string]any{},
				})
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	initRes, err := client.Initialize(ctx)
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if initRes.AgentInfo.Name != "FakeACP" || initRes.ProtocolVersion != 1 {
		t.Fatalf("unexpected initRes: %+v", initRes)
	}

	sessRes, err := client.NewSession(ctx, "/tmp", nil)
	if err != nil {
		t.Fatalf("NewSession failed: %v", err)
	}
	if sessRes.SessionID != "sid-1" || len(sessRes.Models.AvailableModels) != 2 {
		t.Fatalf("unexpected sessRes: %+v", sessRes)
	}

	promptRes, err := client.Prompt(ctx, "sid-1", []map[string]any{{"type": "text", "text": "hello"}})
	if err != nil {
		t.Fatalf("Prompt failed: %v", err)
	}
	if promptRes.StopReason != "end_turn" {
		t.Fatalf("unexpected stopReason: %q", promptRes.StopReason)
	}
	if len(updates) != 3 {
		t.Fatalf("expected 3 updates, got %d (%+v)", len(updates), updates)
	}
	if updates[0].Kind != "thought" || updates[0].Text != "thinking..." {
		t.Fatalf("unexpected thought update: %+v", updates[0])
	}
	if updates[1].Kind != "text" || len(updates[1].Text) != 140*1024 {
		t.Fatalf("unexpected large text update len=%d", len(updates[1].Text))
	}
	if updates[2].Kind != "tool_call_update" || updates[2].RawOutput != "file1\nfile2" {
		t.Fatalf("unexpected tool update: %+v", updates[2])
	}

	if err := client.CloseSession(ctx, "sid-1"); err != nil {
		t.Fatalf("CloseSession failed: %v", err)
	}
	_ = client.Close()

	if err := <-serverErrCh; err != nil {
		t.Fatalf("fake server error: %v", err)
	}
}

func TestParseSessionUpdateFallbacksAndBlockArrays(t *testing.T) {
	rawTool := json.RawMessage(`{
		"sessionUpdate": "tool_call",
		"toolCallId": "tc-2",
		"name": "mcp_opsbox_list_sessions",
		"kind": "other",
		"args": {"session_id": "s1"}
	}`)
	ev, ok := parseSessionUpdate(rawTool, "chat-1", "turn-1")
	if !ok || ev.Title != "mcp_opsbox_list_sessions" || ev.RawInput["session_id"] != "s1" {
		t.Fatalf("expected name/args fallback on tool_call, got: ok=%v ev=%+v", ok, ev)
	}

	rawBlocks := json.RawMessage(`{
		"sessionUpdate": "agent_message_chunk",
		"content": [{"type":"text","text":"Hello "},{"type":"text","text":"OpsBox"}]
	}`)
	evText, ok := parseSessionUpdate(rawBlocks, "chat-1", "turn-1")
	if !ok || evText.Text != "Hello OpsBox" {
		t.Fatalf("expected block-array text extraction, got: ok=%v ev=%+v", ok, evText)
	}
}

func TestConfigOptionsModelsAndSetModelFallback(t *testing.T) {
	var res sessionNewResult
	if err := json.Unmarshal([]byte(`{
		"sessionId": "ses-oc",
		"configOptions": [
			{"id": "mode", "category": "mode", "currentValue": "build", "options": []},
			{"id": "model", "category": "model", "currentValue": "opencode-go/step-5", "options": [
				{"value": "opencode/big-pickle", "name": "Big Pickle"}
			]}
		]
	}`), &res); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	cur, models := res.resolvedModels()
	if cur != "opencode-go/step-5" || len(models) != 1 || models[0].ModelID != "opencode/big-pickle" {
		t.Fatalf("unexpected resolvedModels: cur=%q models=%+v", cur, models)
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	client := NewClientFromStreams(c2sW, s2cR, func() error {
		_ = c2sW.Close()
		_ = s2cR.Close()
		return nil
	})
	defer client.Close()

	var methods []string
	var configVal string
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		defer s2cW.Close()
		defer c2sR.Close()
		r := bufio.NewReader(c2sR)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				return
			}
			var msg rpcMessage
			if err := json.Unmarshal(line, &msg); err != nil {
				return
			}
			methods = append(methods, msg.Method)
			switch msg.Method {
			case "session/set_model":
				b, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(msg.ID),
					"error":   map[string]any{"code": -32601, "message": "Method not found"},
				})
				_, _ = s2cW.Write(append(b, '\n'))
			case "session/set_config_option":
				var p struct {
					ConfigID string `json:"configId"`
					Value    string `json:"value"`
				}
				_ = json.Unmarshal(msg.Params, &p)
				configVal = p.ConfigID + "=" + p.Value
				b, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      json.RawMessage(msg.ID),
					"result":  map[string]any{},
				})
				_, _ = s2cW.Write(append(b, '\n'))
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := client.SetModel(ctx, "ses-oc", "opencode/big-pickle"); err != nil {
		t.Fatalf("SetModel fallback failed: %v", err)
	}
	_ = client.Close()
	<-doneCh

	if len(methods) != 2 || methods[0] != "session/set_model" || methods[1] != "session/set_config_option" {
		t.Fatalf("expected fallback call sequence, got: %v", methods)
	}
	if configVal != "model=opencode/big-pickle" {
		t.Fatalf("unexpected set_config_option payload: %q", configVal)
	}
}
