//go:build server

package main

import (
	"strings"
	"testing"
)

func TestPopoutServerStub(t *testing.T) {
	app := &App{}

	if app.IsPopoutSupported() {
		t.Fatal("expected IsPopoutSupported() == false under server build tag")
	}
	if list := app.ListPopoutWindows(); list != nil {
		t.Fatalf("expected nil ListPopoutWindows in server mode, got %+v", list)
	}
	if _, err := app.OpenPopoutWindow(PopoutSpec{TabType: "terminal", SessionID: "s1"}); err == nil || !strings.Contains(err.Error(), "server mode") {
		t.Fatalf("expected server mode error from OpenPopoutWindow, got %v", err)
	}
	if _, err := app.GetPopoutSpec("popout-1"); err == nil || !strings.Contains(err.Error(), "server mode") {
		t.Fatalf("expected server mode error from GetPopoutSpec, got %v", err)
	}
	if err := app.SyncPopoutPanels("popout-1", nil); err == nil || !strings.Contains(err.Error(), "server mode") {
		t.Fatalf("expected server mode error from SyncPopoutPanels, got %v", err)
	}
	if err := app.DockPopoutWindow("popout-1", PopoutDockUpdate{}); err == nil || !strings.Contains(err.Error(), "server mode") {
		t.Fatalf("expected server mode error from DockPopoutWindow, got %v", err)
	}
}
