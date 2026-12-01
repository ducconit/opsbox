package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ys-ll/uniterm/backend/log"
)

// ClientStarter starts a stdio ACP Client for a given config. Swappable in tests.
type ClientStarter func(ctx context.Context, cfg ClientConfig) (*Client, error)

// MCPProvider returns an optional loopback HTTP MCP server descriptor to inject
// into session/new when cfg.AttachMCP is enabled.
type MCPProvider func() *MCPServerConfig

type turnTelemetry struct {
	textBytes        int
	finalBytes       int
	thoughtBytes     int
	toolCalls        int
	permRequests     int
	unhandledUpdates map[string]int
	fullText         strings.Builder
	finalSegmentText strings.Builder
}

type managedSession struct {
	mu           sync.Mutex
	client       *Client
	acpSessionID string
	fingerprint  string
	currentModel string

	turnID      string
	turnCancel  context.CancelFunc
	autoApprove bool
	emitUpdate  func(UpdateEvent)
	emitPerm    func(PermissionEvent)
	stats       turnTelemetry
}

type pendingPermission struct {
	chatSessionID string
	ch            chan permissionResponse
}

// Manager owns active ACP client subprocesses, per-chat sessions, and pending
// permission prompts across the lifetime of the application.
type Manager struct {
	mu          sync.Mutex
	sessions    map[string]*managedSession
	permissions map[string]*pendingPermission
	mcpProvider MCPProvider
	starter     ClientStarter
	permSeq     atomic.Int64
}

// NewManager creates an ACP session manager.
func NewManager(mcpProvider MCPProvider) *Manager {
	return &Manager{
		sessions:    make(map[string]*managedSession),
		permissions: make(map[string]*pendingPermission),
		mcpProvider: mcpProvider,
		starter:     StartProcess,
	}
}

// SetStarter overrides how Clients are launched (used by unit tests).
func (m *Manager) SetStarter(fn ClientStarter) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		m.starter = StartProcess
		return
	}
	m.starter = fn
}

func (m *Manager) getStarter() ClientStarter {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.starter == nil {
		return StartProcess
	}
	return m.starter
}

// TestConnection performs an ephemeral initialize + session/new (+ optional
// SetModel) handshake and cleanly closes the session/process.
func (m *Manager) TestConnection(ctx context.Context, cfg ClientConfig) (TestResult, error) {
	if strings.TrimSpace(cfg.Command) == "" {
		return TestResult{}, errors.New("acp command is required")
	}
	client, err := m.getStarter()(ctx, cfg)
	if err != nil {
		return TestResult{}, err
	}
	defer client.Close()

	initRes, err := client.Initialize(ctx)
	if err != nil {
		return TestResult{}, fmt.Errorf("acp initialize failed: %w", err)
	}

	sessRes, err := client.NewSession(ctx, cfg.Cwd, nil)
	if err != nil {
		return TestResult{}, fmt.Errorf("acp session/new failed: %w", err)
	}

	currentModel, models := sessRes.resolvedModels()
	if want := strings.TrimSpace(cfg.Model); want != "" && want != currentModel {
		if err := client.SetModel(ctx, sessRes.SessionID, want); err == nil {
			currentModel = want
		}
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = client.CloseSession(closeCtx, sessRes.SessionID)
	cancel()

	return TestResult{
		AgentName:       initRes.AgentInfo.Name,
		AgentVersion:    initRes.AgentInfo.Version,
		ProtocolVersion: initRes.ProtocolVersion,
		SessionID:       sessRes.SessionID,
		CurrentModelID:  currentModel,
		Models:          models,
	}, nil
}

// ListModels returns available models advertised by the ACP agent.
func (m *Manager) ListModels(ctx context.Context, cfg ClientConfig) ([]ModelInfo, error) {
	res, err := m.TestConnection(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return res.Models, nil
}

// SendPrompt sends one user turn to the backing ACP session, streaming updates
// and handling interactive permission prompts until session/prompt completes.
func (m *Manager) SendPrompt(
	ctx context.Context,
	req PromptRequest,
	emitUpdate func(UpdateEvent),
	emitPerm func(PermissionEvent),
) (PromptResult, error) {
	if strings.TrimSpace(req.ChatSessionID) == "" {
		return PromptResult{}, errors.New("chatSessionId is required")
	}
	if strings.TrimSpace(req.Config.Command) == "" {
		return PromptResult{}, errors.New("acp command is required")
	}

	mcpServers := []MCPServerConfig{}
	mcpURL := ""
	if req.Config.AttachMCP && m.mcpProvider != nil {
		if srv := m.mcpProvider(); srv != nil && srv.URL != "" {
			mcpServers = append(mcpServers, *srv)
			mcpURL = srv.URL
		}
	}

	fp := sessionFingerprint(req.Config, mcpURL)
	ms, err := m.ensureSession(ctx, req.ChatSessionID, req.Config, fp, mcpServers)
	if err != nil {
		return PromptResult{}, err
	}

	turnCtx, turnCancel := context.WithCancel(ctx)
	defer turnCancel()

	ms.mu.Lock()
	ms.turnID = req.TurnID
	ms.turnCancel = turnCancel
	ms.autoApprove = req.AutoApprove
	ms.emitUpdate = emitUpdate
	ms.emitPerm = emitPerm
	ms.stats = turnTelemetry{unhandledUpdates: make(map[string]int)}

	wantModel := strings.TrimSpace(req.Config.Model)
	needModelSwitch := wantModel != "" && wantModel != ms.currentModel
	client := ms.client
	acpSessionID := ms.acpSessionID
	ms.mu.Unlock()

	defer func() {
		ms.mu.Lock()
		if ms.turnID == req.TurnID {
			ms.turnCancel = nil
			ms.emitUpdate = nil
			ms.emitPerm = nil
		}
		ms.mu.Unlock()
	}()

	if needModelSwitch {
		if err := client.SetModel(turnCtx, acpSessionID, wantModel); err == nil {
			log.Writef("[acp] set_model ok chat=%s model=%q", req.ChatSessionID, wantModel)
			ms.mu.Lock()
			ms.currentModel = wantModel
			ms.mu.Unlock()
		} else {
			log.Writef("[acp] set_model failed chat=%s model=%q: %v", req.ChatSessionID, wantModel, err)
		}
	}

	blocks := buildPromptBlocks(req.Text, req.Attachments)
	res, err := client.Prompt(turnCtx, acpSessionID, blocks)

	ms.mu.Lock()
	res.Text = ms.stats.fullText.String()
	res.FinalSegmentText = ms.stats.finalSegmentText.String()
	textBytes := ms.stats.textBytes
	finalBytes := ms.stats.finalSegmentText.Len()
	thoughtBytes := ms.stats.thoughtBytes
	toolCalls := ms.stats.toolCalls
	permReqs := ms.stats.permRequests
	unhandled := ms.stats.unhandledUpdates
	ms.mu.Unlock()

	log.Writef("[acp] turn summary chat=%s turn=%s stopReason=%s textBytes=%d finalBytes=%d thoughtBytes=%d toolCalls=%d perms=%d unhandled=%v err=%v",
		req.ChatSessionID, req.TurnID, res.StopReason, textBytes, finalBytes, thoughtBytes, toolCalls, permReqs, unhandled, err)

	if err != nil && !client.Alive() {
		m.evictSessionIfSame(req.ChatSessionID, ms)
	}
	return res, err
}

func (m *Manager) ensureSession(
	ctx context.Context,
	chatSessionID string,
	cfg ClientConfig,
	fp string,
	mcpServers []MCPServerConfig,
) (*managedSession, error) {
	m.mu.Lock()
	existing := m.sessions[chatSessionID]
	if existing != nil {
		existing.mu.Lock()
		alive := existing.client != nil && existing.client.Alive()
		same := existing.fingerprint == fp
		existing.mu.Unlock()
		if alive && same {
			m.mu.Unlock()
			return existing, nil
		}
		delete(m.sessions, chatSessionID)
	}
	m.mu.Unlock()

	if existing != nil {
		closeManagedSession(existing)
	}

	client, err := m.getStarter()(ctx, cfg)
	if err != nil {
		log.Writef("[acp] start process failed cmd=%q: %v", cfg.Command, err)
		return nil, err
	}
	log.Writef("[acp] started subprocess chat=%s cmd=%q args=%v cwd=%q mcpAttached=%d", chatSessionID, cfg.Command, cfg.Args, cfg.Cwd, len(mcpServers))

	ms := &managedSession{
		client:      client,
		fingerprint: fp,
	}

	client.SetHandlers(
		func(raw json.RawMessage) {
			var p sessionUpdateParams
			if err := json.Unmarshal(raw, &p); err != nil {
				return
			}
			ms.mu.Lock()
			emit := ms.emitUpdate
			turnID := ms.turnID
			ev, rawKind, ok := parseSessionUpdateDetailed(p.Update, chatSessionID, turnID)
			if ok {
				switch ev.Kind {
				case "text":
					ms.stats.textBytes += len(ev.Text)
					ms.stats.fullText.WriteString(ev.Text)
					ms.stats.finalSegmentText.WriteString(ev.Text)
					ms.stats.finalBytes = ms.stats.finalSegmentText.Len()
				case "thought":
					ms.stats.thoughtBytes += len(ev.Text)
				case "tool_call":
					ms.stats.toolCalls++
					ms.stats.finalSegmentText.Reset()
					ms.stats.finalBytes = 0
				case "tool_call_update":
					ms.stats.finalSegmentText.Reset()
					ms.stats.finalBytes = 0
				}
			} else if rawKind != "" && rawKind != "available_commands_update" && rawKind != "config_option_update" {
				if ms.stats.unhandledUpdates == nil {
					ms.stats.unhandledUpdates = make(map[string]int)
				}
				ms.stats.unhandledUpdates[rawKind]++
			}
			ms.mu.Unlock()
			if ok && emit != nil {
				emit(ev)
			}
		},
		func(permCtx context.Context, raw json.RawMessage) permissionResponse {
			return m.handlePermissionRequest(permCtx, ms, chatSessionID, raw)
		},
	)

	initRes, err := client.Initialize(ctx)
	if err != nil {
		log.Writef("[acp] initialize failed chat=%s: %v", chatSessionID, err)
		_ = client.Close()
		return nil, fmt.Errorf("acp initialize failed: %w", err)
	}

	sessRes, err := client.NewSession(ctx, cfg.Cwd, mcpServers)
	if err != nil {
		log.Writef("[acp] session/new failed chat=%s: %v", chatSessionID, err)
		_ = client.Close()
		return nil, fmt.Errorf("acp session/new failed: %w", err)
	}
	resolvedModel, _ := sessRes.resolvedModels()
	log.Writef("[acp] session ready chat=%s acpSessionId=%s agent=%q model=%q", chatSessionID, sessRes.SessionID, initRes.AgentInfo.Name, resolvedModel)
	ms.acpSessionID = sessRes.SessionID
	ms.currentModel = resolvedModel

	m.mu.Lock()
	m.sessions[chatSessionID] = ms
	m.mu.Unlock()
	return ms, nil
}

func (m *Manager) handlePermissionRequest(
	permCtx context.Context,
	ms *managedSession,
	chatSessionID string,
	raw json.RawMessage,
) permissionResponse {
	cancelledResp := permissionResponse{Outcome: permissionOutcome{Outcome: "cancelled"}}

	var p permissionRequestParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return cancelledResp
	}

	ms.mu.Lock()
	ms.stats.permRequests++
	emitPerm := ms.emitPerm
	autoApprove := ms.autoApprove
	turnID := ms.turnID
	ms.mu.Unlock()

	if autoApprove && len(p.Options) > 0 {
		chosen := p.Options[0].OptionID
		for _, opt := range p.Options {
			if strings.HasPrefix(opt.Kind, "allow") {
				chosen = opt.OptionID
				break
			}
		}
		if chosen != "" {
			return permissionResponse{
				Outcome: permissionOutcome{
					Outcome:  "selected",
					OptionID: chosen,
				},
			}
		}
	}

	reqID := fmt.Sprintf("acp-perm-%d", m.permSeq.Add(1))
	ch := make(chan permissionResponse, 1)

	m.mu.Lock()
	m.permissions[reqID] = &pendingPermission{
		chatSessionID: chatSessionID,
		ch:            ch,
	}
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.permissions, reqID)
		m.mu.Unlock()
	}()

	if emitPerm != nil {
		opts := p.Options
		if opts == nil {
			opts = []PermissionOption{}
		}
		emitPerm(PermissionEvent{
			RequestID:     reqID,
			ChatSessionID: chatSessionID,
			TurnID:        turnID,
			ToolCallID:    p.ToolCall.ToolCallID,
			Title:         p.ToolCall.Title,
			Kind:          p.ToolCall.Kind,
			RawInput:      p.ToolCall.RawInput,
			Options:       opts,
		})
	} else {
		return cancelledResp
	}

	select {
	case resp := <-ch:
		return resp
	case <-permCtx.Done():
		return cancelledResp
	}
}

// ResolvePermission resolves a pending session/request_permission prompt.
func (m *Manager) ResolvePermission(requestID, optionID string, cancelled bool) error {
	m.mu.Lock()
	pending, ok := m.permissions[requestID]
	if ok {
		delete(m.permissions, requestID)
	}
	m.mu.Unlock()

	if !ok {
		return fmt.Errorf("permission request %q not found or already resolved", requestID)
	}

	resp := permissionResponse{Outcome: permissionOutcome{Outcome: "cancelled"}}
	if !cancelled && optionID != "" {
		resp = permissionResponse{
			Outcome: permissionOutcome{
				Outcome:  "selected",
				OptionID: optionID,
			},
		}
	}
	select {
	case pending.ch <- resp:
	default:
	}
	return nil
}

// CancelPrompt cancels the active turn for chatSessionID.
func (m *Manager) CancelPrompt(chatSessionID string) error {
	m.cancelPendingPermissions(chatSessionID)

	m.mu.Lock()
	ms := m.sessions[chatSessionID]
	m.mu.Unlock()
	if ms == nil {
		return nil
	}

	ms.mu.Lock()
	client := ms.client
	acpSessionID := ms.acpSessionID
	turnCancel := ms.turnCancel
	ms.mu.Unlock()

	if client != nil && acpSessionID != "" && client.Alive() {
		_ = client.Cancel(acpSessionID)
	}
	if turnCancel != nil {
		turnCancel()
	}
	return nil
}

func (m *Manager) cancelPendingPermissions(chatSessionID string) {
	m.mu.Lock()
	var targets []*pendingPermission
	for id, p := range m.permissions {
		if p.chatSessionID == chatSessionID {
			targets = append(targets, p)
			delete(m.permissions, id)
		}
	}
	m.mu.Unlock()

	for _, p := range targets {
		select {
		case p.ch <- permissionResponse{Outcome: permissionOutcome{Outcome: "cancelled"}}:
		default:
		}
	}
}

// CloseSession closes and removes the ACP session associated with chatSessionID.
func (m *Manager) CloseSession(chatSessionID string) {
	m.cancelPendingPermissions(chatSessionID)

	m.mu.Lock()
	ms := m.sessions[chatSessionID]
	delete(m.sessions, chatSessionID)
	m.mu.Unlock()

	if ms != nil {
		closeManagedSession(ms)
	}
}

// CloseAll terminates every managed ACP session and subprocess.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*managedSession, 0, len(m.sessions))
	for id, ms := range m.sessions {
		all = append(all, ms)
		delete(m.sessions, id)
	}
	for id, p := range m.permissions {
		select {
		case p.ch <- permissionResponse{Outcome: permissionOutcome{Outcome: "cancelled"}}:
		default:
		}
		delete(m.permissions, id)
	}
	m.mu.Unlock()

	for _, ms := range all {
		closeManagedSession(ms)
	}
}

func (m *Manager) evictSessionIfSame(chatSessionID string, target *managedSession) {
	m.mu.Lock()
	if m.sessions[chatSessionID] == target {
		delete(m.sessions, chatSessionID)
	}
	m.mu.Unlock()
	closeManagedSession(target)
}

func closeManagedSession(ms *managedSession) {
	ms.mu.Lock()
	client := ms.client
	acpSessionID := ms.acpSessionID
	turnCancel := ms.turnCancel
	ms.mu.Unlock()

	if turnCancel != nil {
		turnCancel()
	}
	if client != nil {
		if acpSessionID != "" && client.Alive() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = client.CloseSession(ctx, acpSessionID)
			cancel()
		}
		_ = client.Close()
	}
}

func sessionFingerprint(cfg ClientConfig, mcpURL string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(cfg.Command))
	b.WriteByte('|')
	for _, a := range cfg.Args {
		b.WriteString(a)
		b.WriteByte('\x00')
	}
	b.WriteByte('|')
	b.WriteString(strings.TrimSpace(cfg.Cwd))
	b.WriteByte('|')
	b.WriteString(mcpURL)
	return b.String()
}

func buildPromptBlocks(text string, attachments []PromptAttachment) []map[string]any {
	blocks := make([]map[string]any, 0, 1+len(attachments))
	var textParts []string
	if strings.TrimSpace(text) != "" {
		textParts = append(textParts, text)
	}
	for _, att := range attachments {
		switch att.Kind {
		case "image":
			if att.Data != "" {
				mime := att.MimeType
				if mime == "" {
					mime = "image/png"
				}
				blocks = append(blocks, map[string]any{
					"type":     "image",
					"mimeType": mime,
					"data":     att.Data,
				})
			}
		default:
			if att.Data != "" {
				label := att.Name
				if label == "" {
					label = "attachment"
				}
				textParts = append(textParts, fmt.Sprintf("[Attachment: %s]\n```\n%s\n```", label, att.Data))
			}
		}
	}
	joined := strings.Join(textParts, "\n\n")
	if joined != "" || len(blocks) == 0 {
		blocks = append([]map[string]any{{"type": "text", "text": joined}}, blocks...)
	}
	return blocks
}
