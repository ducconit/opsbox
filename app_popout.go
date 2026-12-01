// Copyright 2026 OpsBox / uniterm Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !server

package main

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/ys-ll/uniterm/backend/session"
)

// PopoutPanelSpec captures one panel inside a popped-out workspace tab.
type PopoutPanelSpec struct {
	PanelID      string                    `json:"panelId"`
	Title        string                    `json:"title"`
	SessionID    string                    `json:"sessionId"`
	Protocol     string                    `json:"protocol"`
	ConnectionID string                    `json:"connectionId,omitempty"`
	Config       *session.ConnectionConfig `json:"config,omitempty"`
	Snapshot     string                    `json:"snapshot,omitempty"`
}

// PopoutSpec describes a terminal, SFTP, or multi-panel workspace tab
// detached into a standalone OS window.
type PopoutSpec struct {
	WindowID             string                    `json:"windowId"`
	TabType              string                    `json:"tabType"` // "terminal" | "sftp" | "workspace"
	Title                string                    `json:"title"`
	SessionID            string                    `json:"sessionId"`
	Protocol             string                    `json:"protocol"`
	PanelID              string                    `json:"panelId"`
	ConnectionID         string                    `json:"connectionId,omitempty"`
	Config               *session.ConnectionConfig `json:"config,omitempty"`
	InitialPath          string                    `json:"initialPath,omitempty"`
	Snapshot             string                    `json:"snapshot,omitempty"`
	InitialLeftSessionID string                    `json:"initialLeftSessionId,omitempty"`
	InitialLeftTitle     string                    `json:"initialLeftTitle,omitempty"`
	LayoutJSON           string                    `json:"layoutJson,omitempty"`
	Panels               []PopoutPanelSpec         `json:"panels,omitempty"`
	ActivePanelID        string                    `json:"activePanelId,omitempty"`
	HasPosition          bool                      `json:"hasPosition,omitempty"`
	X                    int                       `json:"x,omitempty"`
	Y                    int                       `json:"y,omitempty"`
}

// PopoutDockUpdate carries the latest terminal buffer or workspace layout/panels
// back from a popout window when docking into the main window.
type PopoutDockUpdate struct {
	Snapshot      string            `json:"snapshot,omitempty"`
	LayoutJSON    string            `json:"layoutJson,omitempty"`
	ActivePanelID string            `json:"activePanelId,omitempty"`
	Panels        []PopoutPanelSpec `json:"panels,omitempty"`
}

type popoutWindowEntry struct {
	spec   PopoutSpec
	window *application.WebviewWindow
	docked bool
}

// IsPopoutSupported reports whether multi-window tab tear-off is available
// in the current build (desktop only; false in headless server mode).
func (a *App) IsPopoutSupported() bool {
	return true
}

func normalizePopoutSpec(spec PopoutSpec, windowID string) (PopoutSpec, error) {
	spec.TabType = strings.TrimSpace(spec.TabType)
	spec.SessionID = strings.TrimSpace(spec.SessionID)
	spec.Title = strings.TrimSpace(spec.Title)

	switch spec.TabType {
	case "terminal", "sftp":
		if spec.SessionID == "" {
			return spec, fmt.Errorf("popout requires a live sessionId")
		}
	case "workspace":
		if len(spec.Panels) == 0 {
			return spec, fmt.Errorf("workspace popout requires at least one panel")
		}
		for i := range spec.Panels {
			spec.Panels[i].PanelID = strings.TrimSpace(spec.Panels[i].PanelID)
			spec.Panels[i].SessionID = strings.TrimSpace(spec.Panels[i].SessionID)
			if spec.Panels[i].PanelID == "" || spec.Panels[i].SessionID == "" {
				return spec, fmt.Errorf("workspace popout panel %d requires non-empty panelId and sessionId", i)
			}
		}
		if spec.SessionID == "" {
			spec.SessionID = spec.Panels[0].SessionID
		}
	default:
		return spec, fmt.Errorf("unsupported popout tab type %q", spec.TabType)
	}

	if spec.Title == "" {
		spec.Title = "OpsBox"
	}
	spec.WindowID = windowID
	return spec, nil
}

func collectPopoutSessionIDs(spec PopoutSpec) []string {
	seen := make(map[string]struct{}, 1+len(spec.Panels))
	out := make([]string, 0, 1+len(spec.Panels))
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		if _, ok := seen[id]; ok {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, p := range spec.Panels {
		add(p.SessionID)
	}
	add(spec.SessionID)
	return out
}

func (a *App) findExistingPopoutLocked(sessionIDs []string) (string, *popoutWindowEntry) {
	if len(sessionIDs) == 0 || len(a.popouts) == 0 {
		return "", nil
	}
	wanted := make(map[string]struct{}, len(sessionIDs))
	for _, sid := range sessionIDs {
		sid = strings.TrimSpace(sid)
		if sid != "" {
			wanted[sid] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return "", nil
	}
	for id, entry := range a.popouts {
		if entry == nil || entry.docked {
			continue
		}
		for _, existingSID := range collectPopoutSessionIDs(entry.spec) {
			if _, ok := wanted[existingSID]; ok {
				return id, entry
			}
		}
	}
	return "", nil
}

func (a *App) reservePopoutSpec(spec PopoutSpec) (string, *popoutWindowEntry, *application.WebviewWindow, bool, error) {
	normalized, err := normalizePopoutSpec(spec, "")
	if err != nil {
		return "", nil, nil, false, err
	}
	sessionIDs := collectPopoutSessionIDs(normalized)

	a.popoutsMu.Lock()
	defer a.popoutsMu.Unlock()

	if existingID, existingEntry := a.findExistingPopoutLocked(sessionIDs); existingID != "" {
		return existingID, existingEntry, existingEntry.window, true, nil
	}

	windowID := fmt.Sprintf("popout-%d", a.popoutSeq.Add(1))
	normalized.WindowID = windowID
	if a.popouts == nil {
		a.popouts = make(map[string]*popoutWindowEntry)
	}
	entry := &popoutWindowEntry{
		spec: normalized,
	}
	a.popouts[windowID] = entry
	return windowID, entry, nil, false, nil
}

// OpenPopoutWindow opens a new OS WebView window hosting an already-live
// terminal, SFTP, or workspace tab and returns the assigned windowId.
func (a *App) OpenPopoutWindow(spec PopoutSpec) (string, error) {
	if a.app == nil {
		return "", fmt.Errorf("desktop application window manager is unavailable")
	}

	windowID, entry, existingWin, reused, err := a.reservePopoutSpec(spec)
	if err != nil {
		return "", err
	}
	if reused {
		if existingWin != nil {
			existingWin.Show()
			existingWin.Focus()
		}
		return windowID, nil
	}

	normalized := entry.spec
	title := normalized.Title
	if !strings.HasSuffix(title, "OpsBox") {
		title = title + " — OpsBox"
	}

	escapedID := url.QueryEscape(windowID)
	opts := application.WebviewWindowOptions{
		Name:                   windowID,
		Title:                  title,
		Width:                  1040,
		Height:                 700,
		MinWidth:               520,
		MinHeight:              380,
		URL:                    "/?popout=" + escapedID + "#popout=" + escapedID,
		EnableFileDrop:         true,
		OpenInspectorOnStartup: false,
	}
	if normalized.HasPosition {
		opts.InitialPosition = application.WindowXY
		opts.X = normalized.X
		opts.Y = normalized.Y
	}

	win := a.app.Window.NewWithOptions(additionalWindowOptions(opts))
	if win == nil {
		a.popoutsMu.Lock()
		if a.popouts[windowID] == entry {
			delete(a.popouts, windowID)
		}
		a.popoutsMu.Unlock()
		return "", fmt.Errorf("failed to create popout window")
	}

	a.popoutsMu.Lock()
	if a.popouts[windowID] == entry {
		entry.window = win
	}
	a.popoutsMu.Unlock()

	win.OnWindowEvent(events.Common.WindowClosing, func(_ *application.WindowEvent) {
		a.popoutsMu.Lock()
		entry, ok := a.popouts[windowID]
		if ok {
			delete(a.popouts, windowID)
		}
		a.popoutsMu.Unlock()
		if !ok || entry.docked || a.quitting.Load() {
			return
		}
		sessionIDs := collectPopoutSessionIDs(entry.spec)
		if a.sessionManager != nil && len(sessionIDs) > 0 {
			go func(ids []string) {
				for _, sid := range ids {
					_ = a.CloseSession(sid)
				}
			}(sessionIDs)
		}
		a.emit("popout:closed", map[string]any{
			"windowId":   windowID,
			"sessionId":  entry.spec.SessionID,
			"sessionIds": sessionIDs,
			"panelId":    entry.spec.PanelID,
			"tabType":    entry.spec.TabType,
		})
	})

	win.Show()
	win.Focus()
	return windowID, nil
}

// GetPopoutSpec returns the PopoutSpec assigned to a popout windowId.
func (a *App) GetPopoutSpec(windowID string) (PopoutSpec, error) {
	a.popoutsMu.Lock()
	defer a.popoutsMu.Unlock()
	entry, ok := a.popouts[windowID]
	if !ok {
		return PopoutSpec{}, fmt.Errorf("popout window %q not found", windowID)
	}
	return entry.spec, nil
}

// ListPopoutWindows returns active popout window specifications.
func (a *App) ListPopoutWindows() []PopoutSpec {
	a.popoutsMu.Lock()
	defer a.popoutsMu.Unlock()
	out := make([]PopoutSpec, 0, len(a.popouts))
	for _, entry := range a.popouts {
		out = append(out, entry.spec)
	}
	return out
}

// SyncPopoutPanels updates the tracked panels of an open workspace popout window
// (after duplicating, adding, or closing panels inside that window) so OS [X]
// closes only the currently live child sessions.
func (a *App) SyncPopoutPanels(windowID string, panels []PopoutPanelSpec) error {
	a.popoutsMu.Lock()
	defer a.popoutsMu.Unlock()
	entry, ok := a.popouts[windowID]
	if !ok {
		return fmt.Errorf("popout window %q not found", windowID)
	}
	if entry.spec.TabType != "workspace" {
		return nil
	}
	copied := make([]PopoutPanelSpec, 0, len(panels))
	for _, p := range panels {
		p.PanelID = strings.TrimSpace(p.PanelID)
		p.SessionID = strings.TrimSpace(p.SessionID)
		if p.PanelID != "" && p.SessionID != "" {
			copied = append(copied, p)
		}
	}
	entry.spec.Panels = copied
	if len(copied) > 0 {
		entry.spec.SessionID = copied[0].SessionID
	} else {
		entry.spec.SessionID = ""
	}
	return nil
}

// DockPopoutWindow moves a popped-out tab back into the main window (preserving
// the latest terminal buffer snapshot or workspace layout/panels) and closes the popout window.
func (a *App) DockPopoutWindow(windowID string, update PopoutDockUpdate) error {
	a.popoutsMu.Lock()
	entry, ok := a.popouts[windowID]
	if !ok {
		a.popoutsMu.Unlock()
		return fmt.Errorf("popout window %q not found", windowID)
	}
	entry.docked = true
	if entry.spec.TabType == "workspace" {
		if update.LayoutJSON != "" {
			entry.spec.LayoutJSON = update.LayoutJSON
		}
		entry.spec.ActivePanelID = update.ActivePanelID
		entry.spec.Panels = update.Panels
		if len(update.Panels) > 0 {
			entry.spec.SessionID = update.Panels[0].SessionID
		} else {
			entry.spec.SessionID = ""
		}
	} else if update.Snapshot != "" {
		entry.spec.Snapshot = update.Snapshot
	}
	spec := entry.spec
	win := entry.window
	delete(a.popouts, windowID)
	a.popoutsMu.Unlock()

	a.emit("popout:dock", spec)

	if a.window != nil {
		a.window.Show()
		a.window.Focus()
	}
	if win != nil {
		win.Close()
	}
	return nil
}

func (a *App) closeAllPopoutWindows() {
	a.popoutsMu.Lock()
	windows := make([]*application.WebviewWindow, 0, len(a.popouts))
	for id, entry := range a.popouts {
		entry.docked = true
		if entry.window != nil {
			windows = append(windows, entry.window)
		}
		delete(a.popouts, id)
	}
	a.popoutsMu.Unlock()

	for _, win := range windows {
		win.Close()
	}
}
