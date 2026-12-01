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

	if _, err := normalizePopoutSpec(PopoutSpec{TabType: "workspace"}, "popout-1"); err == nil {
		t.Fatal("expected error for workspace with zero panels")
	}

	if _, err := normalizePopoutSpec(PopoutSpec{
		TabType: "workspace",
		Panels:  []PopoutPanelSpec{{PanelID: "p1", SessionID: ""}},
	}, "popout-1"); err == nil {
		t.Fatal("expected error for workspace panel missing sessionId")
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
	if err := app.DockPopoutWindow("popout-1", PopoutDockUpdate{Snapshot: "updated buffer\r\n"}); err != nil {
		t.Fatalf("DockPopoutWindow unexpected error: %v", err)
	}
	if len(app.ListPopoutWindows()) != 0 {
		t.Fatalf("expected popout list to be empty after dock")
	}

	if _, err := app.GetPopoutSpec("popout-1"); err == nil {
		t.Fatal("expected GetPopoutSpec after dock to return not found error")
	}

	// Workspace popout validation, deduplicated session collection, and dock update.
	wsSpec, err := normalizePopoutSpec(PopoutSpec{
		TabType:       "workspace",
		Title:         "prod-split",
		ActivePanelID: "p1",
		LayoutJSON:    `{"root":{"type":"leaf","panelId":"p1"}}`,
		Panels: []PopoutPanelSpec{
			{PanelID: "p1", Title: "web-1", SessionID: "ws-s1", Protocol: "ssh"},
			{PanelID: "p2", Title: "web-2", SessionID: "ws-s2", Protocol: "ssh"},
		},
	}, "popout-ws")
	if err != nil {
		t.Fatalf("normalizePopoutSpec workspace unexpected error: %v", err)
	}
	if wsSpec.SessionID != "ws-s1" {
		t.Fatalf("expected primary sessionId ws-s1, got %q", wsSpec.SessionID)
	}
	ids := collectPopoutSessionIDs(wsSpec)
	if len(ids) != 2 || ids[0] != "ws-s1" || ids[1] != "ws-s2" {
		t.Fatalf("unexpected collected session ids: %v", ids)
	}

	app.popouts[wsSpec.WindowID] = &popoutWindowEntry{spec: wsSpec}
	if err := app.SyncPopoutPanels("popout-ws", []PopoutPanelSpec{
		{PanelID: "p2", Title: "web-2", SessionID: "ws-s2", Protocol: "ssh"},
		{PanelID: "p3", Title: "web-3", SessionID: "ws-s3", Protocol: "ssh"},
	}); err != nil {
		t.Fatalf("SyncPopoutPanels error: %v", err)
	}
	synced, err := app.GetPopoutSpec("popout-ws")
	if err != nil {
		t.Fatalf("GetPopoutSpec after sync error: %v", err)
	}
	syncedIDs := collectPopoutSessionIDs(synced)
	if len(syncedIDs) != 2 || syncedIDs[0] != "ws-s2" || syncedIDs[1] != "ws-s3" {
		t.Fatalf("expected synced sessions [ws-s2 ws-s3], got %v", syncedIDs)
	}

	if err := app.DockPopoutWindow("popout-ws", PopoutDockUpdate{
		LayoutJSON:    `{"root":{"type":"leaf","panelId":"p2"}}`,
		ActivePanelID: "p2",
		Panels:        []PopoutPanelSpec{{PanelID: "p2", Title: "web-2", SessionID: "ws-s2", Protocol: "ssh", Snapshot: "ansi-2"}},
	}); err != nil {
		t.Fatalf("DockPopoutWindow workspace error: %v", err)
	}

	// Docking an emptied workspace must replace Panels with empty slice and clear primary SessionID.
	app.popouts["popout-ws-empty"] = &popoutWindowEntry{spec: wsSpec}
	if err := app.DockPopoutWindow("popout-ws-empty", PopoutDockUpdate{
		LayoutJSON:    `{"root":{"type":"leaf","panelId":""}}`,
		ActivePanelID: "",
		Panels:        nil,
	}); err != nil {
		t.Fatalf("DockPopoutWindow emptied workspace error: %v", err)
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

func TestFindExistingPopoutAndReserveDeduplication(t *testing.T) {
	app := &App{}

	// 1. Reserve first terminal popout cleanly.
	win1, entry1, _, reused1, err := app.reservePopoutSpec(PopoutSpec{
		TabType:   "terminal",
		Title:     "web-1",
		SessionID: "sess-a",
	})
	if err != nil {
		t.Fatalf("reserve first popout error: %v", err)
	}
	if reused1 || entry1 == nil || win1 != "popout-1" {
		t.Fatalf("unexpected first reservation: win=%q reused=%v entry=%v", win1, reused1, entry1)
	}

	// 2. Duplicate single-tab sessionId reuses existing windowId without creating a second entry.
	winDup, _, _, reusedDup, err := app.reservePopoutSpec(PopoutSpec{
		TabType:   "terminal",
		Title:     "web-1-dup",
		SessionID: "sess-a",
	})
	if err != nil {
		t.Fatalf("reserve duplicate popout error: %v", err)
	}
	if !reusedDup || winDup != win1 {
		t.Fatalf("expected reuse of %q, got win=%q reused=%v", win1, winDup, reusedDup)
	}
	if got := len(app.ListPopoutWindows()); got != 1 {
		t.Fatalf("expected 1 entry after duplicate, got %d", got)
	}

	// 3. Reserve workspace with disjoint sessions.
	winWs, _, _, reusedWs, err := app.reservePopoutSpec(PopoutSpec{
		TabType: "workspace",
		Title:   "prod-ws",
		Panels: []PopoutPanelSpec{
			{PanelID: "p1", SessionID: "ws-s1"},
			{PanelID: "p2", SessionID: "ws-s2"},
		},
	})
	if err != nil {
		t.Fatalf("reserve workspace popout error: %v", err)
	}
	if reusedWs || winWs != "popout-2" {
		t.Fatalf("unexpected workspace reservation: win=%q reused=%v", winWs, reusedWs)
	}

	// 4. Overlapping workspace or terminal sharing a panel sessionId reuses existing workspace windowId.
	winOverlap, _, _, reusedOverlap, err := app.reservePopoutSpec(PopoutSpec{
		TabType: "workspace",
		Title:   "prod-ws-dup",
		Panels: []PopoutPanelSpec{
			{PanelID: "p9", SessionID: "ws-s2"},
			{PanelID: "p10", SessionID: "ws-s3"},
		},
	})
	if err != nil {
		t.Fatalf("reserve overlapping workspace error: %v", err)
	}
	if !reusedOverlap || winOverlap != winWs {
		t.Fatalf("expected reuse of %q for overlapping workspace, got win=%q reused=%v", winWs, winOverlap, reusedOverlap)
	}
	if got := len(app.ListPopoutWindows()); got != 2 {
		t.Fatalf("expected 2 entries total, got %d", got)
	}
}
