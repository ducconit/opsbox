package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"time"

	"github.com/ys-ll/uniterm/backend/acp"
	"github.com/ys-ll/uniterm/backend/log"
	"github.com/ys-ll/uniterm/backend/mcp"
	"github.com/ys-ll/uniterm/backend/serverpolicy"
)

func (a *App) ensureACPManager() *acp.Manager {
	a.acpOnce.Do(func() {
		a.acpManager = acp.NewManager(a.acpLoopbackMCPConfig)
	})
	return a.acpManager
}

func (a *App) acpLoopbackMCPConfig() *acp.MCPServerConfig {
	a.acpMCPMu.Lock()
	if a.acpMCPToken == "" || a.acpMCPTokenHash == "" {
		a.acpMCPToken, a.acpMCPTokenHash = mcp.GenerateToken()
	}
	token := a.acpMCPToken

	// Prefer the user-configured MCP server if it is already running.
	var port int
	if a.mcpServer != nil && a.mcpServer.Running() {
		port = a.mcpServer.Port()
	} else {
		// Otherwise auto-start a dedicated internal loopback-only MCP server
		// on an ephemeral 127.0.0.1 port accepting only the in-memory ACP token.
		if a.acpMCPServer == nil {
			a.acpMCPServer = mcp.NewServer(a.buildMCPEnv(func(hash string) string {
				if a.resolveInternalACPMCPToken(hash) {
					return "acp-internal"
				}
				return ""
			}))
		}
		if !a.acpMCPServer.Running() {
			if err := a.acpMCPServer.Start(0, false); err != nil {
				log.Writef("[acp] internal loopback MCP server start failed: %v", err)
				a.acpMCPMu.Unlock()
				return nil
			}
			log.Writef("[acp] started internal loopback MCP server on 127.0.0.1:%d", a.acpMCPServer.Port())
		}
		port = a.acpMCPServer.Port()
	}
	a.acpMCPMu.Unlock()

	if port <= 0 {
		return nil
	}

	log.Writef("[acp] attaching OpsBox MCP endpoint http://127.0.0.1:%d/mcp", port)
	return &acp.MCPServerConfig{
		Type: "http",
		Name: "opsbox",
		URL:  fmt.Sprintf("http://127.0.0.1:%d/mcp", port),
		Headers: []acp.HTTPHeader{
			{Name: "Authorization", Value: "Bearer " + token},
		},
	}
}

func (a *App) resolveInternalACPMCPToken(hash string) bool {
	if hash == "" {
		return false
	}
	a.acpMCPMu.Lock()
	expected := a.acpMCPTokenHash
	a.acpMCPMu.Unlock()
	if expected == "" || len(hash) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hash), []byte(expected)) == 1
}

func (a *App) closeACP() {
	if a.acpManager != nil {
		a.acpManager.CloseAll()
	}
	a.acpMCPMu.Lock()
	srv := a.acpMCPServer
	a.acpMCPMu.Unlock()
	if srv != nil {
		srv.Stop()
	}
}

// ACPTestConnection probes an ACP stdio agent via initialize + session/new and
// returns agent metadata plus available models.
func (a *App) ACPTestConnection(cfg acp.ClientConfig) (acp.TestResult, error) {
	if err := a.requireServerGroup(serverpolicy.GroupMCPClientProcess); err != nil {
		return acp.TestResult{}, err
	}
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	defer cancel()
	res, err := a.ensureACPManager().TestConnection(ctx, cfg)
	if err != nil {
		log.Writef("[acp] test connection failed (%s): %v", cfg.Command, err)
	} else {
		log.Writef("[acp] test connection ok (%s -> %s %s, models=%d)", cfg.Command, res.AgentName, res.AgentVersion, len(res.Models))
	}
	return res, err
}

// ACPListModels queries available models advertised by the ACP stdio agent.
func (a *App) ACPListModels(cfg acp.ClientConfig) ([]acp.ModelInfo, error) {
	if err := a.requireServerGroup(serverpolicy.GroupMCPClientProcess); err != nil {
		return nil, err
	}
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	defer cancel()
	return a.ensureACPManager().ListModels(ctx, cfg)
}

// ACPSendPrompt runs one user prompt turn against the ACP agent bound to
// req.ChatSessionID, streaming updates ("acp:update") and permission requests
// ("acp:permission") over Wails events.
func (a *App) ACPSendPrompt(req acp.PromptRequest) (acp.PromptResult, error) {
	if err := a.requireServerGroup(serverpolicy.GroupMCPClientProcess); err != nil {
		return acp.PromptResult{}, err
	}
	baseCtx := a.ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	log.Writef("[acp] send prompt chat=%s turn=%s cmd=%q model=%q attachMcp=%v", req.ChatSessionID, req.TurnID, req.Config.Command, req.Config.Model, req.Config.AttachMCP)
	res, err := a.ensureACPManager().SendPrompt(
		baseCtx,
		req,
		func(ev acp.UpdateEvent) {
			a.emit("acp:update", ev)
		},
		func(ev acp.PermissionEvent) {
			a.emit("acp:permission", ev)
		},
	)
	if err != nil {
		log.Writef("[acp] send prompt error chat=%s turn=%s: %v", req.ChatSessionID, req.TurnID, err)
	} else {
		log.Writef("[acp] send prompt done chat=%s turn=%s stopReason=%s", req.ChatSessionID, req.TurnID, res.StopReason)
	}
	return res, err
}

// ACPCancelPrompt cancels the currently running ACP turn for chatSessionID.
func (a *App) ACPCancelPrompt(chatSessionID string) error {
	if a.acpManager == nil {
		return nil
	}
	log.Writef("[acp] cancel prompt chat=%s", chatSessionID)
	return a.acpManager.CancelPrompt(chatSessionID)
}

// ACPResolvePermission answers an interactive ACP permission prompt.
func (a *App) ACPResolvePermission(requestID, optionID string, cancelled bool) error {
	if a.acpManager == nil {
		return fmt.Errorf("acp manager not initialized")
	}
	return a.acpManager.ResolvePermission(requestID, optionID, cancelled)
}

// ACPCloseSession closes and cleans up the ACP subprocess for chatSessionID.
func (a *App) ACPCloseSession(chatSessionID string) {
	if a.acpManager != nil {
		a.acpManager.CloseSession(chatSessionID)
	}
}
