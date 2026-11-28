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

// PopoutSpec describes a terminal or SFTP tab detached into a standalone OS window.
type PopoutSpec struct {
	WindowID             string                    `json:"windowId"`
	TabType              string                    `json:"tabType"` // "terminal" | "sftp"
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
	if spec.TabType != "terminal" && spec.TabType != "sftp" {
		return spec, fmt.Errorf("unsupported popout tab type %q", spec.TabType)
	}
	if spec.SessionID == "" {
		return spec, fmt.Errorf("popout requires a live sessionId")
	}
	if spec.Title == "" {
		spec.Title = "OpsBox"
	}
	spec.WindowID = windowID
	return spec, nil
}

// OpenPopoutWindow opens a new OS WebView window hosting an already-live
// terminal or SFTP session identified by spec.SessionID and returns the assigned windowId.
func (a *App) OpenPopoutWindow(spec PopoutSpec) (string, error) {
	if a.app == nil {
		return "", fmt.Errorf("desktop application window manager is unavailable")
	}

	windowID := fmt.Sprintf("popout-%d", a.popoutSeq.Add(1))
	normalized, err := normalizePopoutSpec(spec, windowID)
	if err != nil {
		return "", err
	}

	title := normalized.Title
	if !strings.HasSuffix(title, "OpsBox") {
		title = title + " — OpsBox"
	}

	win := a.app.Window.NewWithOptions(additionalWindowOptions(application.WebviewWindowOptions{
		Name:                   windowID,
		Title:                  title,
		Width:                  1040,
		Height:                 700,
		MinWidth:               520,
		MinHeight:              380,
		URL:                    "/?popout=" + url.QueryEscape(windowID),
		EnableFileDrop:         true,
		OpenInspectorOnStartup: false,
	}))
	if win == nil {
		return "", fmt.Errorf("failed to create popout window")
	}

	a.popoutsMu.Lock()
	if a.popouts == nil {
		a.popouts = make(map[string]*popoutWindowEntry)
	}
	a.popouts[windowID] = &popoutWindowEntry{
		spec:   normalized,
		window: win,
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
		if a.sessionManager != nil && entry.spec.SessionID != "" {
			sid := entry.spec.SessionID
			go func() { _ = a.CloseSession(sid) }()
		}
		a.emit("popout:closed", map[string]any{
			"windowId":  windowID,
			"sessionId": entry.spec.SessionID,
			"panelId":   entry.spec.PanelID,
			"tabType":   entry.spec.TabType,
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

// DockPopoutWindow moves a popped-out tab back into the main window (preserving
// the latest terminal buffer snapshot if provided) and closes the popout window.
func (a *App) DockPopoutWindow(windowID string, snapshot string) error {
	a.popoutsMu.Lock()
	entry, ok := a.popouts[windowID]
	if !ok {
		a.popoutsMu.Unlock()
		return fmt.Errorf("popout window %q not found", windowID)
	}
	entry.docked = true
	if snapshot != "" {
		entry.spec.Snapshot = snapshot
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
