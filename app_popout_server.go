// Copyright 2026 OpsBox / uniterm Authors
// SPDX-License-Identifier: Apache-2.0

//go:build server

package main

import (
	"fmt"

	"github.com/ys-ll/uniterm/backend/session"
)

// PopoutPanelSpec matches the desktop PopoutPanelSpec binding shape.
type PopoutPanelSpec struct {
	PanelID      string                    `json:"panelId"`
	Title        string                    `json:"title"`
	SessionID    string                    `json:"sessionId"`
	Protocol     string                    `json:"protocol"`
	ConnectionID string                    `json:"connectionId,omitempty"`
	Config       *session.ConnectionConfig `json:"config,omitempty"`
	Snapshot     string                    `json:"snapshot,omitempty"`
}

// PopoutSpec matches the desktop PopoutSpec binding shape so Wails bindings and
// headless server builds share a consistent API signature.
type PopoutSpec struct {
	WindowID             string                    `json:"windowId"`
	TabType              string                    `json:"tabType"`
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

// PopoutDockUpdate matches the desktop PopoutDockUpdate binding shape.
type PopoutDockUpdate struct {
	Snapshot      string            `json:"snapshot,omitempty"`
	LayoutJSON    string            `json:"layoutJson,omitempty"`
	ActivePanelID string            `json:"activePanelId,omitempty"`
	Panels        []PopoutPanelSpec `json:"panels,omitempty"`
}

type popoutWindowEntry struct {
	spec PopoutSpec
}

// IsPopoutSupported is false in headless server builds.
func (a *App) IsPopoutSupported() bool {
	return false
}

// OpenPopoutWindow is unsupported in headless server mode.
func (a *App) OpenPopoutWindow(_ PopoutSpec) (string, error) {
	return "", fmt.Errorf("popout windows are not supported in server mode")
}

// GetPopoutSpec is unsupported in headless server mode.
func (a *App) GetPopoutSpec(_ string) (PopoutSpec, error) {
	return PopoutSpec{}, fmt.Errorf("popout windows are not supported in server mode")
}

// ListPopoutWindows returns an empty list in headless server mode.
func (a *App) ListPopoutWindows() []PopoutSpec {
	return nil
}

// SyncPopoutPanels is unsupported in headless server mode.
func (a *App) SyncPopoutPanels(_ string, _ []PopoutPanelSpec) error {
	return fmt.Errorf("popout windows are not supported in server mode")
}

// DockPopoutWindow is unsupported in headless server mode.
func (a *App) DockPopoutWindow(_ string, _ PopoutDockUpdate) error {
	return fmt.Errorf("popout windows are not supported in server mode")
}

func (a *App) closeAllPopoutWindows() {}
