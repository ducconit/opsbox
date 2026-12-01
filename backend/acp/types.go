package acp

import (
	"encoding/json"
	"strings"
)

// ACPProtocolVersion is the Agent Client Protocol v1 integer version.
const ACPProtocolVersion = 1

// rpcError mirrors a JSON-RPC 2.0 error object.
type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// rpcMessage handles inbound and outbound JSON-RPC 2.0 frames.
type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// HTTPHeader configures an HTTP header on an ACP HTTP MCP server entry.
type HTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MCPServerConfig configures an MCP server passed to ACP session/new.
type MCPServerConfig struct {
	Type    string       `json:"type"`
	Name    string       `json:"name"`
	URL     string       `json:"url"`
	Headers []HTTPHeader `json:"headers,omitempty"`
}

// ClientConfig configures how OpsBox launches and talks to an ACP stdio agent.
type ClientConfig struct {
	Command   string            `json:"command"`
	Args      []string          `json:"args,omitempty"`
	Cwd       string            `json:"cwd,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Model     string            `json:"model,omitempty"`
	AttachMCP bool              `json:"attachMcp,omitempty"`
}

// AgentInfo describes the remote ACP agent reported by initialize.
type AgentInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ModelInfo describes one model advertised in session/new.
type ModelInfo struct {
	ModelID     string `json:"modelId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// TestResult summarizes a successful ACP initialize + session/new probe.
type TestResult struct {
	AgentName       string      `json:"agentName"`
	AgentVersion    string      `json:"agentVersion"`
	ProtocolVersion int         `json:"protocolVersion"`
	SessionID       string      `json:"sessionId"`
	CurrentModelID  string      `json:"currentModelId,omitempty"`
	Models          []ModelInfo `json:"models"`
}

// PromptAttachment represents a user attachment forwarded in session/prompt.
type PromptAttachment struct {
	Kind     string `json:"kind"` // "image" | "text"
	Name     string `json:"name"`
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data"`
}

// PromptRequest is the frontend-to-backend request to run one ACP turn.
type PromptRequest struct {
	ChatSessionID string             `json:"chatSessionId"`
	TurnID        string             `json:"turnId"`
	Config        ClientConfig       `json:"config"`
	Text          string             `json:"text"`
	Attachments   []PromptAttachment `json:"attachments,omitempty"`
	AutoApprove   bool               `json:"autoApprove,omitempty"`
}

// PromptResult is returned when session/prompt finishes.
type PromptResult struct {
	SessionID        string `json:"sessionId"`
	StopReason       string `json:"stopReason"`
	Text             string `json:"text,omitempty"`
	FinalSegmentText string `json:"finalSegmentText,omitempty"`
}

// UpdateEvent is emitted to the frontend on "acp:update".
type UpdateEvent struct {
	ChatSessionID string         `json:"chatSessionId"`
	TurnID        string         `json:"turnId"`
	Kind          string         `json:"kind"` // "text" | "thought" | "tool_call" | "tool_call_update" | "session_info" | "usage"
	Text          string         `json:"text,omitempty"`
	ToolCallID    string         `json:"toolCallId,omitempty"`
	Title         string         `json:"title,omitempty"`
	ToolKind      string         `json:"toolKind,omitempty"`
	Status        string         `json:"status,omitempty"`
	RawInput      map[string]any `json:"rawInput,omitempty"`
	RawOutput     string         `json:"rawOutput,omitempty"`
}

// PermissionOption is one selectable decision in session/request_permission.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind,omitempty"`
}

// PermissionEvent is emitted to the frontend on "acp:permission".
type PermissionEvent struct {
	RequestID     string             `json:"requestId"`
	ChatSessionID string             `json:"chatSessionId"`
	TurnID        string             `json:"turnId"`
	ToolCallID    string             `json:"toolCallId,omitempty"`
	Title         string             `json:"title,omitempty"`
	Kind          string             `json:"kind,omitempty"`
	RawInput      map[string]any     `json:"rawInput,omitempty"`
	Options       []PermissionOption `json:"options"`
}

type initializeResult struct {
	ProtocolVersion int       `json:"protocolVersion"`
	AgentInfo       AgentInfo `json:"agentInfo"`
}

type sessionConfigOptionChoice struct {
	Value       string `json:"value"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type sessionConfigOption struct {
	ID           string                      `json:"id"`
	Name         string                      `json:"name"`
	Category     string                      `json:"category,omitempty"`
	Type         string                      `json:"type,omitempty"`
	CurrentValue string                      `json:"currentValue,omitempty"`
	Options      []sessionConfigOptionChoice `json:"options,omitempty"`
}

type sessionNewResult struct {
	SessionID string `json:"sessionId"`
	Models    struct {
		CurrentModelID  string      `json:"currentModelId"`
		AvailableModels []ModelInfo `json:"availableModels"`
	} `json:"models"`
	ConfigOptions []sessionConfigOption `json:"configOptions,omitempty"`
}

func (r sessionNewResult) resolvedModels() (string, []ModelInfo) {
	if len(r.Models.AvailableModels) > 0 || r.Models.CurrentModelID != "" {
		models := r.Models.AvailableModels
		if models == nil {
			models = []ModelInfo{}
		}
		return r.Models.CurrentModelID, models
	}
	for _, opt := range r.ConfigOptions {
		if opt.Category == "model" || opt.ID == "model" {
			models := make([]ModelInfo, 0, len(opt.Options))
			for _, choice := range opt.Options {
				models = append(models, ModelInfo{
					ModelID:     choice.Value,
					Name:        choice.Name,
					Description: choice.Description,
				})
			}
			return opt.CurrentValue, models
		}
	}
	return "", []ModelInfo{}
}

type sessionUpdateParams struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

type rawSessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	Title         string          `json:"title,omitempty"`
	Name          string          `json:"name,omitempty"`
	Kind          string          `json:"kind,omitempty"`
	Status        string          `json:"status,omitempty"`
	RawInput      map[string]any  `json:"rawInput,omitempty"`
	Args          map[string]any  `json:"args,omitempty"`
	RawOutput     any             `json:"rawOutput,omitempty"`
	Content       json.RawMessage `json:"content,omitempty"`
}

type permissionRequestParams struct {
	SessionID string `json:"sessionId"`
	ToolCall  struct {
		ToolCallID string         `json:"toolCallId"`
		Title      string         `json:"title"`
		Kind       string         `json:"kind"`
		RawInput   map[string]any `json:"rawInput"`
	} `json:"toolCall"`
	Options []PermissionOption `json:"options"`
}

type permissionOutcome struct {
	Outcome  string `json:"outcome"` // "selected" | "cancelled"
	OptionID string `json:"optionId,omitempty"`
}

type permissionResponse struct {
	Outcome permissionOutcome `json:"outcome"`
}

// parseSessionUpdate maps a raw ACP session/update payload into an UpdateEvent.
// Returns ok=false for non-UI/config updates that do not need streaming display.
func parseSessionUpdate(raw json.RawMessage, chatSessionID, turnID string) (UpdateEvent, bool) {
	ev, _, ok := parseSessionUpdateDetailed(raw, chatSessionID, turnID)
	return ev, ok
}

func parseSessionUpdateDetailed(raw json.RawMessage, chatSessionID, turnID string) (UpdateEvent, string, bool) {
	var u rawSessionUpdate
	if err := json.Unmarshal(raw, &u); err != nil {
		return UpdateEvent{}, "", false
	}

	ev := UpdateEvent{
		ChatSessionID: chatSessionID,
		TurnID:        turnID,
	}

	switch u.SessionUpdate {
	case "agent_message_chunk":
		ev.Kind = "text"
		ev.Text = extractContentText(u.Content)
		return ev, u.SessionUpdate, ev.Text != ""
	case "agent_thought_chunk":
		ev.Kind = "thought"
		ev.Text = extractContentText(u.Content)
		return ev, u.SessionUpdate, ev.Text != ""
	case "tool_call":
		ev.Kind = "tool_call"
		ev.ToolCallID = u.ToolCallID
		ev.Title = u.Title
		if ev.Title == "" {
			ev.Title = u.Name
		}
		ev.ToolKind = u.Kind
		ev.Status = u.Status
		ev.RawInput = u.RawInput
		if len(ev.RawInput) == 0 && len(u.Args) > 0 {
			ev.RawInput = u.Args
		}
		return ev, u.SessionUpdate, true
	case "tool_call_update":
		ev.Kind = "tool_call_update"
		ev.ToolCallID = u.ToolCallID
		ev.Title = u.Title
		if ev.Title == "" {
			ev.Title = u.Name
		}
		ev.ToolKind = u.Kind
		ev.Status = u.Status
		ev.RawInput = u.RawInput
		if len(ev.RawInput) == 0 && len(u.Args) > 0 {
			ev.RawInput = u.Args
		}
		ev.RawOutput = formatToolUpdateOutput(u.RawOutput, u.Content)
		return ev, u.SessionUpdate, true
	case "session_info_update":
		ev.Kind = "session_info"
		ev.Title = u.Title
		return ev, u.SessionUpdate, u.Title != ""
	case "usage_update":
		ev.Kind = "usage"
		return ev, u.SessionUpdate, true
	default:
		return UpdateEvent{}, u.SessionUpdate, false
	}
}

func extractContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var single struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &single); err == nil {
		if single.Text != "" {
			return single.Text
		}
		if single.Content != nil && single.Content.Text != "" {
			return single.Content.Text
		}
	}
	var blocks []struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Content *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &blocks); err == nil && len(blocks) > 0 {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			} else if b.Content != nil && b.Content.Text != "" {
				parts = append(parts, b.Content.Text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "")
		}
	}
	return ""
}

func formatToolUpdateOutput(rawOutput any, content json.RawMessage) string {
	var parts []string
	if len(content) > 0 {
		var blocks []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Content *struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(content, &blocks); err == nil {
			for _, b := range blocks {
				if b.Text != "" {
					parts = append(parts, b.Text)
				} else if b.Content != nil && b.Content.Text != "" {
					parts = append(parts, b.Content.Text)
				}
			}
		} else if t := extractContentText(content); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if rawOutput == nil {
		return ""
	}
	switch v := rawOutput.(type) {
	case string:
		return v
	default:
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return ""
		}
		return string(b)
	}
}
