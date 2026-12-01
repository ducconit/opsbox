package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"
)

type fakeAgentScript struct {
	mu           sync.Mutex
	gotMCP       []MCPServerConfig
	gotModels    []string
	gotCancelled bool
	holdPrompt   chan struct{}
}

func startFakeAgent(t *testing.T, script *fakeAgentScript) ClientStarter {
	t.Helper()
	return func(_ context.Context, _ ClientConfig) (*Client, error) {
		c2sR, c2sW := io.Pipe()
		s2cR, s2cW := io.Pipe()

		client := NewClientFromStreams(c2sW, s2cR, func() error {
			_ = c2sW.Close()
			_ = s2cR.Close()
			if script.holdPrompt != nil {
				select {
				case <-script.holdPrompt:
				default:
					close(script.holdPrompt)
				}
			}
			return nil
		})

		go func() {
			defer s2cW.Close()
			defer c2sR.Close()
			r := bufio.NewReaderSize(c2sR, 64*1024)
			var sendMu sync.Mutex
			send := func(v any) {
				b, _ := json.Marshal(v)
				b = append(b, '\n')
				sendMu.Lock()
				_, _ = s2cW.Write(b)
				sendMu.Unlock()
			}

			permReplies := make(chan struct {
				ID     int64              `json:"id"`
				Result permissionResponse `json:"result"`
			}, 4)

			for {
				line, err := r.ReadBytes('\n')
				if err != nil {
					return
				}
				var msg rpcMessage
				if err := json.Unmarshal(line, &msg); err != nil {
					return
				}

				if msg.Method == "" && len(msg.ID) > 0 {
					var pr struct {
						ID     int64              `json:"id"`
						Result permissionResponse `json:"result"`
					}
					if json.Unmarshal(line, &pr) == nil {
						permReplies <- pr
					}
					continue
				}

				switch msg.Method {
				case "initialize":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result": map[string]any{
							"protocolVersion": 1,
							"agentInfo":       map[string]string{"name": "MockAgent", "version": "0.1"},
						},
					})
				case "session/new":
					var p struct {
						MCPServers []MCPServerConfig `json:"mcpServers"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					script.mu.Lock()
					script.gotMCP = p.MCPServers
					script.mu.Unlock()
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result": map[string]any{
							"sessionId": "acp-sid-1",
							"models": map[string]any{
								"currentModelId": "m1",
								"availableModels": []map[string]string{
									{"modelId": "m1", "name": "Model 1"},
									{"modelId": "m2", "name": "Model 2"},
								},
							},
						},
					})
				case "session/set_model":
					var p struct {
						ModelID string `json:"modelId"`
					}
					_ = json.Unmarshal(msg.Params, &p)
					script.mu.Lock()
					script.gotModels = append(script.gotModels, p.ModelID)
					script.mu.Unlock()
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result":  map[string]any{},
					})
				case "session/cancel":
					script.mu.Lock()
					script.gotCancelled = true
					script.mu.Unlock()
				case "session/prompt":
					reqID := json.RawMessage(append([]byte(nil), msg.ID...))
					go func() {
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      501,
							"method":  "session/request_permission",
							"params": map[string]any{
								"sessionId": "acp-sid-1",
								"toolCall": map[string]any{
									"toolCallId": "tc-perm",
									"title":      "Check host",
									"kind":       "execute",
								},
								"options": []map[string]string{
									{"optionId": "allow_once", "name": "Allow once", "kind": "allow_once"},
									{"optionId": "reject_once", "name": "Reject", "kind": "reject_once"},
								},
							},
						})
						pr := <-permReplies
						if script.holdPrompt != nil {
							<-script.holdPrompt
						}
						send(map[string]any{
							"jsonrpc": "2.0",
							"method":  "session/update",
							"params": map[string]any{
								"sessionId": "acp-sid-1",
								"update": map[string]any{
									"sessionUpdate": "agent_message_chunk",
									"content":       map[string]any{"type": "text", "text": pr.Result.Outcome.Outcome + ":" + pr.Result.Outcome.OptionID},
								},
							},
						})
						send(map[string]any{
							"jsonrpc": "2.0",
							"id":      reqID,
							"result":  map[string]any{"stopReason": "end_turn"},
						})
					}()
				case "session/close":
					send(map[string]any{
						"jsonrpc": "2.0",
						"id":      json.RawMessage(msg.ID),
						"result":  map[string]any{},
					})
				}
			}
		}()
		return client, nil
	}
}

func TestManagerTestConnectionListModelsAndAttachMCP(t *testing.T) {
	script := &fakeAgentScript{}
	mgr := NewManager(func() *MCPServerConfig {
		return &MCPServerConfig{
			Type:    "http",
			Name:    "opsbox",
			URL:     "http://127.0.0.1:22123/mcp",
			Headers: []HTTPHeader{{Name: "Authorization", Value: "Bearer secret-tok"}},
		}
	})
	mgr.SetStarter(startFakeAgent(t, script))
	defer mgr.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	cfg := ClientConfig{Command: "mock-acp", Model: "m2", AttachMCP: true}
	res, err := mgr.TestConnection(ctx, cfg)
	if err != nil {
		t.Fatalf("TestConnection error: %v", err)
	}
	if res.AgentName != "MockAgent" || len(res.Models) != 2 || res.CurrentModelID != "m2" {
		t.Fatalf("unexpected TestResult: %+v", res)
	}

	models, err := mgr.ListModels(ctx, cfg)
	if err != nil || len(models) != 2 {
		t.Fatalf("ListModels unexpected: err=%v models=%+v", err, models)
	}

	var texts []string
	var mu sync.Mutex
	promptRes, err := mgr.SendPrompt(ctx, PromptRequest{
		ChatSessionID: "chat-auto",
		TurnID:        "t-1",
		Config:        cfg,
		Text:          "run check",
		AutoApprove:   true,
	}, func(ev UpdateEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "text" {
			texts = append(texts, ev.Text)
		}
	}, func(PermissionEvent) {
		t.Errorf("permission event should not be emitted when AutoApprove=true")
	})
	if err != nil {
		t.Fatalf("SendPrompt error: %v", err)
	}
	if promptRes.StopReason != "end_turn" {
		t.Fatalf("unexpected stopReason: %q", promptRes.StopReason)
	}
	if promptRes.Text != "selected:allow_once" || promptRes.FinalSegmentText != "selected:allow_once" {
		t.Fatalf("unexpected PromptResult text fields: Text=%q FinalSegmentText=%q", promptRes.Text, promptRes.FinalSegmentText)
	}
	if len(texts) != 1 || texts[0] != "selected:allow_once" {
		t.Fatalf("unexpected auto-approved texts: %+v", texts)
	}
	script.mu.Lock()
	defer script.mu.Unlock()
	if len(script.gotMCP) != 1 || script.gotMCP[0].URL != "http://127.0.0.1:22123/mcp" {
		t.Fatalf("expected attached OpsBox MCP config, got: %+v", script.gotMCP)
	}
}

func TestManagerInteractivePermissionAndCancel(t *testing.T) {
	script := &fakeAgentScript{}
	mgr := NewManager(nil)
	mgr.SetStarter(startFakeAgent(t, script))
	defer mgr.CloseAll()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	permCh := make(chan PermissionEvent, 1)
	var textOut string
	var mu sync.Mutex

	go func() {
		ev := <-permCh
		if ev.Title != "Check host" || len(ev.Options) != 2 {
			t.Errorf("unexpected permission event: %+v", ev)
		}
		if err := mgr.ResolvePermission(ev.RequestID, "allow_once", false); err != nil {
			t.Errorf("ResolvePermission failed: %v", err)
		}
	}()

	_, err := mgr.SendPrompt(ctx, PromptRequest{
		ChatSessionID: "chat-ui",
		TurnID:        "t-1",
		Config:        ClientConfig{Command: "mock-acp"},
		Text:          "hi",
	}, func(ev UpdateEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == "text" {
			textOut += ev.Text
		}
	}, func(ev PermissionEvent) {
		permCh <- ev
	})
	if err != nil {
		t.Fatalf("SendPrompt failed: %v", err)
	}
	if textOut != "selected:allow_once" {
		t.Fatalf("expected selected:allow_once, got %q", textOut)
	}

	// Verify CancelPrompt unblocks pending permission and sends session/cancel.
	script.holdPrompt = make(chan struct{})
	perm2Ch := make(chan PermissionEvent, 1)
	errCh := make(chan error, 1)
	go func() {
		_, err := mgr.SendPrompt(ctx, PromptRequest{
			ChatSessionID: "chat-ui",
			TurnID:        "t-2",
			Config:        ClientConfig{Command: "mock-acp"},
			Text:          "cancel me",
		}, nil, func(ev PermissionEvent) {
			perm2Ch <- ev
		})
		errCh <- err
	}()

	<-perm2Ch
	if err := mgr.CancelPrompt("chat-ui"); err != nil {
		t.Fatalf("CancelPrompt error: %v", err)
	}
	close(script.holdPrompt)
	err = <-errCh
	if err == nil {
		t.Fatalf("expected prompt error after cancellation")
	}
}
