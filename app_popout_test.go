//go:build !server

package main

import (
	"testing"
)

func TestPopoutSpecRegistryAndDock(t *testing.T) {
	app := &App{
		popouts: make(map[string]*popoutWindowEntry),
	}

	if !app.IsPopoutSupported() {
		t.Fatal("expected IsPopoutSupported to be true on desktop build")
	}

	if _, err := normalizePopoutSpec(PopoutSpec{TabType: "ai", SessionID: "s1"}, "popout-1"); err == nil {
		t.Fatal("expected error for unsupported popout tab type")
	}

	if _, err := normalizePopoutSpec(PopoutSpec{TabType: "terminal", SessionID: ""}, "popout-1"); err == nil {
		t.Fatal("expected error for empty sessionId")
	}

	spec, err := normalizePopoutSpec(PopoutSpec{
		TabType:   "terminal",
		SessionID: "sess-term-1",
		PanelID:   "panel-1",
		Protocol:  "ssh",
		Snapshot:  "initial prompt\r\n",
	}, "popout-1")
	if err != nil {
		t.Fatalf("normalizePopoutSpec unexpected error: %v", err)
	}
	if spec.Title != "OpsBox" {
		t.Fatalf("expected default title OpsBox, got %q", spec.Title)
	}

	app.popouts[spec.WindowID] = &popoutWindowEntry{spec: spec}

	got, err := app.GetPopoutSpec("popout-1")
	if err != nil {
		t.Fatalf("GetPopoutSpec unexpected error: %v", err)
	}
	if got.SessionID != "sess-term-1" || got.Snapshot != "initial prompt\r\n" {
		t.Fatalf("unexpected spec: %+v", got)
	}

	list := app.ListPopoutWindows()
	if len(list) != 1 || list[0].WindowID != "popout-1" {
		t.Fatalf("unexpected list: %+v", list)
	}

	// Dock without GUI window closes cleanly from registry without panicking.
	if err := app.DockPopoutWindow("popout-1", "updated buffer\r\n"); err != nil {
		t.Fatalf("DockPopoutWindow unexpected error: %v", err)
	}
	if len(app.ListPopoutWindows()) != 0 {
		t.Fatalf("expected popout list to be empty after dock")
	}

	if _, err := app.GetPopoutSpec("popout-1"); err == nil {
		t.Fatal("expected GetPopoutSpec after dock to return not found error")
	}
}

func TestPopoutCloseAllClearsRegistry(t *testing.T) {
	app := &App{
		popouts: map[string]*popoutWindowEntry{
			"popout-1": {spec: PopoutSpec{WindowID: "popout-1", TabType: "sftp", SessionID: "s1"}},
			"popout-2": {spec: PopoutSpec{WindowID: "popout-2", TabType: "terminal", SessionID: "s2"}},
		},
	}

	app.closeAllPopoutWindows()
	if len(app.ListPopoutWindows()) != 0 {
		t.Fatalf("expected all popouts cleared, got %d", len(app.ListPopoutWindows()))
	}
}
