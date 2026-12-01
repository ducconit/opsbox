package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ys-ll/uniterm/backend/acp"
	"github.com/ys-ll/uniterm/backend/mcp"
	"github.com/ys-ll/uniterm/backend/store"
)

func TestResolveInternalACPMCPToken(t *testing.T) {
	a := &App{}
	tok, hash := mcp.GenerateToken()
	if tok == "" || hash == "" {
		t.Fatal("expected non-empty token and hash")
	}

	if a.resolveInternalACPMCPToken(hash) {
		t.Fatal("expected false before internal hash is set")
	}

	a.acpMCPMu.Lock()
	a.acpMCPToken = tok
	a.acpMCPTokenHash = hash
	a.acpMCPMu.Unlock()

	if !a.resolveInternalACPMCPToken(hash) {
		t.Fatal("expected matching hash to resolve as internal token")
	}
	if a.resolveInternalACPMCPToken("deadbeef") {
		t.Fatal("expected wrong hash to be rejected")
	}
	if got := a.mcpResolveToken(hash); got != "acp-internal" {
		t.Fatalf("expected mcpResolveToken to return acp-internal, got %q", got)
	}
}

func TestACPServerPolicyGate(t *testing.T) {
	// Empty zero-value App in server builds denies optional groups unless policy allows.
	a := &App{}
	if !serverMode {
		// On desktop builds, missing command fails validation cleanly.
		_, err := a.ACPTestConnection(acp.ClientConfig{})
		if err == nil || !strings.Contains(err.Error(), "command") {
			t.Fatalf("expected command validation error on desktop build, got: %v", err)
		}
		return
	}

	if _, err := a.ACPTestConnection(acp.ClientConfig{Command: "agy"}); err == nil {
		t.Fatal("expected server policy rejection for ACPTestConnection")
	}
	if _, err := a.ACPListModels(acp.ClientConfig{Command: "agy"}); err == nil {
		t.Fatal("expected server policy rejection for ACPListModels")
	}
	if _, err := a.ACPSendPrompt(acp.PromptRequest{ChatSessionID: "c1", Config: acp.ClientConfig{Command: "agy"}}); err == nil {
		t.Fatal("expected server policy rejection for ACPSendPrompt")
	}
}

func TestACPLoopbackMCPAutoStartAndClose(t *testing.T) {
	a := &App{}
	cfg := a.acpLoopbackMCPConfig()
	if cfg == nil {
		t.Fatal("expected acpLoopbackMCPConfig to auto-start internal loopback MCP server")
	}
	defer a.closeACP()

	if !strings.HasPrefix(cfg.URL, "http://127.0.0.1:") || !strings.HasSuffix(cfg.URL, "/mcp") {
		t.Fatalf("unexpected loopback MCP URL: %q", cfg.URL)
	}
	if len(cfg.Headers) != 1 || !strings.HasPrefix(cfg.Headers[0].Value, "Bearer ") {
		t.Fatalf("expected Authorization Bearer header, got: %+v", cfg.Headers)
	}
	if a.acpMCPServer == nil || !a.acpMCPServer.Running() {
		t.Fatal("expected internal acpMCPServer to be running")
	}
	if got := a.mcpResolveToken(mcp.HashToken(strings.TrimPrefix(cfg.Headers[0].Value, "Bearer "))); got != "acp-internal" {
		t.Fatalf("expected internal token to validate, got %q", got)
	}
	if got := a.mcpResolveToken(mcp.HashToken("invalid-token")); got != "" {
		t.Fatalf("expected invalid token to be rejected, got %q", got)
	}

	a.closeACP()
	if a.acpMCPServer.Running() {
		t.Fatal("expected closeACP to stop internal acpMCPServer")
	}
}

func TestAIModelConfigACPJSONRoundTrip(t *testing.T) {
	orig := store.AIModelConfig{
		ID:           "m-acp",
		Name:         "Antigravity CLI",
		Protocol:     "acp",
		Model:        "gemini-4-neon-high",
		ACPCommand:   "agy",
		ACPArgs:      []string{"acp", "--stdio"},
		ACPCwd:       "/tmp/work",
		ACPAttachMCP: true,
	}
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var got store.AIModelConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if got.Protocol != "acp" || got.ACPCommand != "agy" || len(got.ACPArgs) != 2 || got.ACPCwd != "/tmp/work" || !got.ACPAttachMCP {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
}
