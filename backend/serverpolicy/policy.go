package serverpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ys-ll/uniterm/backend/log"
)

// Group identifies a server-mode capability boundary controlled by operator policy.
type Group string

const (
	GroupLocalServices    Group = "localServices"
	GroupExternalEditor   Group = "externalEditor"
	GroupLocalFilesystem  Group = "localFilesystem"
	GroupNativeDialogs    Group = "nativeDialogs"
	GroupMCPServer        Group = "mcpServer"
	GroupMCPClientProcess Group = "mcpClientProcess"
	GroupUpdate           Group = "update"
	GroupPacketCapture    Group = "packetCapture"
	GroupFirewall         Group = "firewall"
	GroupX11Desktop       Group = "x11Desktop"
	GroupWorkerDocker     Group = "workerDocker"
	GroupAdmin            Group = "admin"
)

// Policy defines which optional server-mode feature groups an operator has
// explicitly opted into. All optional groups default to false and require
// IAcceptRisk: true; Admin is permanently denied regardless of config.
type Policy struct {
	LocalServices    bool `json:"localServices"`
	ExternalEditor   bool `json:"externalEditor"`
	LocalFilesystem  bool `json:"localFilesystem"`
	NativeDialogs    bool `json:"nativeDialogs"`
	MCPServer        bool `json:"mcpServer"`
	MCPClientProcess bool `json:"mcpClientProcess"`
	Update           bool `json:"update"`
	PacketCapture    bool `json:"packetCapture"`
	Firewall         bool `json:"firewall"`
	X11Desktop       bool `json:"x11Desktop"`
	WorkerDocker     bool `json:"workerDocker"`
	IAcceptRisk      bool `json:"iAcceptRisk"`
}

// Parse strictly decodes a JSON policy object. Unknown keys, non-object JSON,
// non-boolean values, or trailing tokens fail closed.
func Parse(raw []byte) (Policy, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Policy{}, errors.New("server policy must be a JSON object")
	}

	// Ensure all values are strictly JSON booleans (no null, numbers, strings).
	var rawMap map[string]any
	if err := json.Unmarshal(trimmed, &rawMap); err != nil {
		return Policy{}, fmt.Errorf("invalid server policy JSON: %w", err)
	}
	for k, v := range rawMap {
		if _, ok := v.(bool); !ok {
			return Policy{}, fmt.Errorf("server policy key %q must be a boolean", k)
		}
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var p Policy
	if err := dec.Decode(&p); err != nil {
		return Policy{}, fmt.Errorf("invalid server policy schema: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Policy{}, errors.New("unexpected trailing data in server policy")
	}
	return p, nil
}

// Allows reports whether group g is permitted by p.
func (p Policy) Allows(g Group) bool {
	if g == GroupAdmin {
		return false
	}
	if !p.IAcceptRisk {
		return false
	}
	switch g {
	case GroupLocalServices:
		return p.LocalServices
	case GroupExternalEditor:
		return p.ExternalEditor
	case GroupLocalFilesystem:
		return p.LocalFilesystem
	case GroupNativeDialogs:
		return p.NativeDialogs
	case GroupMCPServer:
		return p.MCPServer
	case GroupMCPClientProcess:
		return p.MCPClientProcess
	case GroupUpdate:
		return p.Update
	case GroupPacketCapture:
		return p.PacketCapture
	case GroupFirewall:
		return p.Firewall
	case GroupX11Desktop:
		return p.X11Desktop
	case GroupWorkerDocker:
		return p.WorkerDocker
	default:
		return false
	}
}

// LoadFromEnv loads the operator policy from UNITERM_SERVER_POLICY_FILE (first
// precedence) or UNITERM_SERVER_POLICY. Any parse or I/O failure fails closed.
func LoadFromEnv() (Policy, error) {
	if filePath := strings.TrimSpace(os.Getenv("UNITERM_SERVER_POLICY_FILE")); filePath != "" {
		data, err := os.ReadFile(filePath)
		if err != nil {
			return Policy{}, fmt.Errorf("read UNITERM_SERVER_POLICY_FILE: %w", err)
		}
		p, err := Parse(data)
		if err != nil {
			return Policy{}, fmt.Errorf("parse UNITERM_SERVER_POLICY_FILE: %w", err)
		}
		return p, nil
	}
	if raw := strings.TrimSpace(os.Getenv("UNITERM_SERVER_POLICY")); raw != "" {
		p, err := Parse([]byte(raw))
		if err != nil {
			return Policy{}, fmt.Errorf("parse UNITERM_SERVER_POLICY: %w", err)
		}
		return p, nil
	}
	return Policy{}, nil
}

var (
	currentOnce   sync.Once
	currentPolicy Policy
)

// Current returns the process-wide operator policy loaded once at startup.
func Current() Policy {
	currentOnce.Do(func() {
		p, err := LoadFromEnv()
		if err != nil {
			log.Writef("[serverpolicy] fail-closed due to policy error: %v", err)
			currentPolicy = Policy{}
			return
		}
		currentPolicy = p
	})
	return currentPolicy
}

// ConfineLocalPath resolves rawPath (including symlinks up to the deepest
// existing ancestor) and verifies it falls inside at least one of roots.
func ConfineLocalPath(rawPath string, roots []string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", errors.New("empty path is denied in server mode")
	}

	absTarget, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("resolve path: %w", err)
	}
	resolvedTarget, err := evalSymlinksWithMissingTail(absTarget)
	if err != nil {
		return "", fmt.Errorf("canonicalize path: %w", err)
	}

	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		absRoot, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		resolvedRoot, err := evalSymlinksWithMissingTail(absRoot)
		if err != nil {
			continue
		}
		if isWithinRoot(resolvedRoot, resolvedTarget) {
			return resolvedTarget, nil
		}
	}
	return "", fmt.Errorf("path %q is outside allowed tenant roots", rawPath)
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// evalSymlinksWithMissingTail canonicalizes the deepest existing ancestor of p
// via filepath.EvalSymlinks and re-appends any non-existent trailing path
// components cleanly (for save/export/write destinations not created yet).
func evalSymlinksWithMissingTail(p string) (string, error) {
	clean := filepath.Clean(p)
	var tail []string
	cur := clean
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			out := resolved
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}
