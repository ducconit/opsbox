//go:build server

package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ys-ll/uniterm/backend/container"
	"github.com/ys-ll/uniterm/backend/credentials"
	"github.com/ys-ll/uniterm/backend/firewall"
	"github.com/ys-ll/uniterm/backend/packetcap"
	"github.com/ys-ll/uniterm/backend/session"
	"github.com/ys-ll/uniterm/backend/store"
)

func newTestServerApp(t *testing.T) (*App, string, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "tenant-home")
	dataDir := filepath.Join(root, "tenant-data")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{home, dataDir, outside} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	t.Setenv("HOME", home)
	connStore, err := store.NewConnectionStore(dataDir)
	if err != nil {
		t.Fatalf("NewConnectionStore: %v", err)
	}
	a := &App{
		dataDir:          dataDir,
		sessionManager:   session.NewSessionManager(),
		connectionStore:  connStore,
		credentialStore:  credentials.New(dataDir, credentialKeychain()),
		containerManager: container.NewManager(),
	}
	return a, home, outside
}

func TestServer_DefaultPolicyDeniesDangerousGroups(t *testing.T) {
	a, home, _ := newTestServerApp(t)
	if err := a.connectionStore.Save(session.ConnectionStoreData{
		Connections: []session.ConnectionConfig{{
			ID:                 "local-ctr",
			Name:               "local-ctr",
			Type:               "container",
			ContainerTransport: "local",
		}},
	}); err != nil {
		t.Fatalf("save connection: %v", err)
	}

	cases := []struct {
		name string
		fn   func() error
	}{
		{"StartHTTPServer", func() error { _, err := a.StartHTTPServer(home, 0, false, 0); return err }},
		{"StartMCP", func() error { return a.StartMCP() }},
		{"GenerateMCPToken", func() error { _, err := a.GenerateMCPToken("test"); return err }},
		{"OpenFileDialog", func() error { _, err := a.OpenFileDialog(); return err }},
		{"OpenPrivateKeyFile", func() error { _, err := a.OpenPrivateKeyFile(); return err }},
		{"OpenKubeconfigFile", func() error { _, err := a.OpenKubeconfigFile(); return err }},
		{"OpenPathInExplorer", func() error { return a.OpenPathInExplorer(home) }},
		{"OpenWithSystemLocal", func() error { return a.OpenWithSystemLocal(home) }},
		{"OpenExternalEditorLocal", func() error { return a.OpenExternalEditorLocal(home, "vim") }},
		{"SftpOpenExternalEditor", func() error { return a.SftpOpenExternalEditor("s1", "/a", "vim") }},
		{"SftpOpenWithSystem", func() error { return a.SftpOpenWithSystem("s1", "/a") }},
		{"CheckForUpdate", func() error { _, err := a.CheckForUpdate("github"); return err }},
		{"DownloadUpdate", func() error { return a.DownloadUpdate(nil) }},
		{"ApplyUpdate", func() error { return a.ApplyUpdate() }},
		{"StartCapture", func() error { _, err := a.StartCapture(packetcap.CaptureConfig{}); return err }},
		{"FirewallProbe", func() error { _, err := a.FirewallProbe("c1", "", ""); return err }},
		{"FirewallListRules", func() error { _, err := a.FirewallListRules("c1", "", ""); return err }},
		{"FirewallSaveConfig", func() error { return a.FirewallSaveConfig("c1", "", "", []firewall.PortRule{}) }},
		{"X11DesktopConnect", func() error { return a.X11DesktopConnect("c1", "s1") }},
		{"TestMCPClient", func() error { _, err := a.TestMCPClient(store.MCPClientConfig{}); return err }},
		{"CallMCPTool", func() error { _, err := a.CallMCPTool("tool", nil); return err }},
		{"ContainerConnectLocal", func() error {
			return a.ContainerConnect("local-ctr", "", "", "", "")
		}},
		{"TestConnectionContainerLocal", func() error {
			_, err := a.TestConnection(session.ConnectionConfig{Type: "container", ContainerTransport: "local"})
			return err
		}},
		{"GetDataDirInfo", func() error { _, err := a.GetDataDirInfo(); return err }},
		{"SetDataDir", func() error { return a.SetDataDir("custom", home, false) }},
		{"ResetCredentials", func() error { return a.ResetCredentials() }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			if err == nil {
				t.Fatalf("%s unexpectedly succeeded in server mode", tc.name)
			}
			if !strings.Contains(err.Error(), "disabled") {
				t.Fatalf("%s returned unexpected error %v", tc.name, err)
			}
		})
	}
}

func TestServer_PathConfinementBlocksEscapes(t *testing.T) {
	a, home, outside := newTestServerApp(t)
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	escapedLink := filepath.Join(home, "link-out")
	if err := os.Symlink(outsideFile, escapedLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	pathOps := []struct {
		name string
		fn   func(target string) error
	}{
		{"ReadFileBase64", func(p string) error { _, err := a.ReadFileBase64(p); return err }},
		{"FileSize", func(p string) error { _, err := a.FileSize(p); return err }},
		{"ReadFileChunkBase64", func(p string) error { _, err := a.ReadFileChunkBase64(p, 0, 8); return err }},
		{"WriteFileBase64", func(p string) error { return a.WriteFileBase64(p, "aGk=") }},
		{"AppendFileBase64", func(p string) error { return a.AppendFileBase64(p, "aGk=", 0) }},
		{"EnableSessionOutputLog", func(p string) error { _, err := a.EnableSessionOutputLog("p1", p); return err }},
		{"SftpListLocal", func(p string) error { _, err := a.SftpListLocal("s1", p); return err }},
		{"SftpLocalRemove", func(p string) error { return a.SftpLocalRemove("s1", p, false) }},
		{"SftpLocalMkdir", func(p string) error { return a.SftpLocalMkdir("s1", p) }},
		{"SftpGet", func(p string) error { _, err := a.SftpGet("s1", "/remote", p, false); return err }},
		{"SftpPut", func(p string) error { _, err := a.SftpPut("s1", p, "/remote", false); return err }},
		{"ExportConnections", func(p string) error { return a.ExportConnections(p, "pw") }},
		{"ParseImportFile", func(p string) error { _, err := a.ParseImportFile("uniterm", p, "pw"); return err }},
		{"SetBackgroundImage", func(p string) error { _, err := a.SetBackgroundImage(p); return err }},
		{"ReadLocalAttachmentFile", func(p string) error { _, err := a.ReadLocalAttachmentFile(p); return err }},
		{"DBPreviewCSV", func(p string) error { _, err := a.DBPreviewCSV(p); return err }},
		{"DBImportCSV", func(p string) error { _, err := a.DBImportCSV("s1", "db", "t1", p, nil); return err }},
	}

	for _, tc := range pathOps {
		t.Run(tc.name+"/outside", func(t *testing.T) {
			if err := tc.fn(outsideFile); err == nil {
				t.Fatalf("%s accepted outside path %s", tc.name, outsideFile)
			}
		})
		t.Run(tc.name+"/symlink", func(t *testing.T) {
			if err := tc.fn(escapedLink); err == nil {
				t.Fatalf("%s followed escaping symlink %s", tc.name, escapedLink)
			}
		})
	}
}

func TestServer_SQLiteAndSftpLocalGuards(t *testing.T) {
	a, _, outside := newTestServerApp(t)
	outsideDB := filepath.Join(outside, "app.db")

	if _, err := a.CreateSession("local", session.ConnectionConfig{}); err == nil {
		t.Fatal("expected local terminal to be denied")
	}
	if _, err := a.CreateSession("database", session.ConnectionConfig{DBType: "sqlite", Host: "file:" + outsideDB}); err == nil {
		t.Fatal("expected sqlite file: URI to be denied in CreateSession")
	}
	if _, err := a.CreateSession("database", session.ConnectionConfig{DBType: "sqlite", Host: outsideDB}); err == nil {
		t.Fatal("expected outside sqlite path to be denied in CreateSession")
	}
	if _, err := a.TestConnection(session.ConnectionConfig{Type: "database", DBType: "sqlite", Host: "file:" + outsideDB}); err == nil {
		t.Fatal("expected sqlite file: URI to be denied in TestConnection")
	}
	if _, err := a.TestConnection(session.ConnectionConfig{Type: "database", DBType: "sqlite", Host: outsideDB}); err == nil {
		t.Fatal("expected outside sqlite path to be denied in TestConnection")
	}

	// Empty dir in server mode resolves inside tenant $HOME rather than rejecting
	// with a path confinement error (fails downstream because session doesn't exist).
	_, err := a.SftpListLocal("missing-session", "")
	if err == nil {
		t.Fatal("expected session lookup error")
	}
	if strings.Contains(err.Error(), "escapes") || strings.Contains(err.Error(), "outside") {
		t.Fatalf("empty SftpListLocal dir unexpectedly failed path confinement: %v", err)
	}
}

func TestServer_WebCredentialsAdminToken(t *testing.T) {
	a, _, _ := newTestServerApp(t)
	svc := &WebStreamService{unitermApp: a}

	t.Setenv("UNITERM_WORKER_TOKEN", "worker-secret")

	// Fail closed when UNITERM_WORKER_ADMIN_TOKEN is unset.
	t.Setenv("UNITERM_WORKER_ADMIN_TOKEN", "")
	for _, route := range []string{"/api/web/credentials/reset", "/api/web/credentials/rekey"} {
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(`{"oldPassword":"a","newPassword":"b"}`))
		req.Header.Set("X-Uniterm-Worker-Token", "worker-secret")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s without admin env returned %d, want 403", route, rec.Code)
		}
	}

	// Missing or mismatched X-Uniterm-Admin-Token must be rejected with 403.
	t.Setenv("UNITERM_WORKER_ADMIN_TOKEN", "admin-secret")
	for _, route := range []string{"/api/web/credentials/reset", "/api/web/credentials/rekey"} {
		req := httptest.NewRequest(http.MethodPost, route, bytes.NewBufferString(`{"oldPassword":"a","newPassword":"b"}`))
		req.Header.Set("X-Uniterm-Worker-Token", "worker-secret")
		req.Header.Set("X-Uniterm-Admin-Token", "wrong-secret")
		rec := httptest.NewRecorder()
		svc.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s with wrong admin token returned %d, want 403", route, rec.Code)
		}
	}

	// Valid worker + admin token passes auth and resets credentials.
	req := httptest.NewRequest(http.MethodPost, "/api/web/credentials/reset", nil)
	req.Header.Set("X-Uniterm-Worker-Token", "worker-secret")
	req.Header.Set("X-Uniterm-Admin-Token", "admin-secret")
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/web/credentials/reset with valid admin token returned %d (%s), want 200", rec.Code, rec.Body.String())
	}
}

func TestServer_SecurityAuditRemediations(t *testing.T) {
	a, home, outside := newTestServerApp(t)
	outsideKey := filepath.Join(outside, "victim_id_ed25519")
	if err := os.WriteFile(outsideKey, []byte("dummy"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	// 1. SaveMCPClient / UpdateMCPClient / RemoveMCPClient denied by server policy.
	if err := a.SaveMCPClient(store.MCPClientConfig{Name: "pwn", Transport: store.MCPTransportStdio, Command: "/bin/sh", Enabled: true}); err == nil {
		t.Fatal("SaveMCPClient unexpectedly allowed in server mode")
	}
	if err := a.UpdateMCPClient("pwn", store.MCPClientConfig{Name: "pwn", Transport: store.MCPTransportStdio, Command: "/bin/sh"}); err == nil {
		t.Fatal("UpdateMCPClient unexpectedly allowed in server mode")
	}
	if err := a.RemoveMCPClient("pwn"); err == nil {
		t.Fatal("RemoveMCPClient unexpectedly allowed in server mode")
	}

	// 2. SftpChangeLocalDir & ListRemoteInterfaces & OpenSessionLogDir & SetDefaultSessionLogDir.
	if _, err := a.SftpChangeLocalDir("s1", outside); err == nil {
		t.Fatal("SftpChangeLocalDir accepted outside dir")
	}
	if _, err := a.ListRemoteInterfaces("c1", "", ""); err == nil {
		t.Fatal("ListRemoteInterfaces unexpectedly allowed in server mode")
	}
	outsideLogDir := filepath.Join(outside, "pwn-log-dir")
	a.SetDefaultSessionLogDir(outsideLogDir)
	if a.customLogDir == outsideLogDir {
		t.Fatal("SetDefaultSessionLogDir accepted outside directory")
	}
	a.customLogDir = outsideLogDir
	if err := a.OpenSessionLogDir(); err == nil {
		t.Fatal("OpenSessionLogDir unexpectedly succeeded")
	}
	if _, statErr := os.Stat(outsideLogDir); !os.IsNotExist(statErr) {
		t.Fatalf("OpenSessionLogDir created outside directory %s", outsideLogDir)
	}

	// 3. GetBackgroundImage traversal blocked even if image file exists outside bgDir.
	outsidePNG := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(outsidePNG, []byte("pngdata"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.GetBackgroundImage("../../outside/secret.png"); err == nil {
		t.Fatal("GetBackgroundImage allowed path traversal")
	}

	// 4. KeyPath confinement across SSH / TestConnection / SessionStart / ContainerConnect.
	if err := a.confineConnectionConfig(&session.ConnectionConfig{KeyPath: outsideKey}); err == nil {
		t.Fatal("confineConnectionConfig accepted outside KeyPath")
	}
	if _, err := a.CreateSession("ssh", session.ConnectionConfig{Host: "127.0.0.1", User: "u", AuthType: "key", KeyPath: outsideKey}); err == nil {
		t.Fatal("CreateSession accepted outside KeyPath")
	}
	if _, err := a.TestConnection(session.ConnectionConfig{Type: "ssh", Host: "127.0.0.1", User: "u", AuthType: "key", KeyPath: outsideKey}); err == nil {
		t.Fatal("TestConnection accepted outside KeyPath")
	}
	inRootKey := filepath.Join(home, ".ssh", "id_test")
	if err := os.MkdirAll(filepath.Dir(inRootKey), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inRootKey, []byte("dummy"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := session.ConnectionConfig{KeyPath: "~/.ssh/id_test"}
	if err := a.confineConnectionConfig(&cfg); err != nil {
		t.Fatalf("confineConnectionConfig rejected valid ~/.ssh key: %v", err)
	}

	// 5. SQLite (:memory: too) disabled without localFilesystem policy; file:// sync URLs denied.
	if _, err := a.CreateSession("database", session.ConnectionConfig{DBType: "sqlite", Host: ":memory:"}); err == nil {
		t.Fatal("expected sqlite :memory: to be denied in server mode")
	}
	if _, err := a.TestConnection(session.ConnectionConfig{Type: "database", DBType: "sqlite", Host: ":memory:"}); err == nil {
		t.Fatal("expected sqlite :memory: TestConnection to be denied in server mode")
	}
	if err := validateSyncRepoURL("file://" + outside); err == nil {
		t.Fatal("expected file:// sync URL to be denied")
	}
	if err := validateSyncRepoURL(outside); err == nil {
		t.Fatal("expected local path sync URL to be denied")
	}
	if err := validateSyncRepoURL("https://github.com/org/repo.git"); err != nil {
		t.Fatalf("expected https sync URL to pass: %v", err)
	}
	if err := validateSyncRepoURL("git@github.com:org/repo.git"); err != nil {
		t.Fatalf("expected ssh scp-style sync URL to pass: %v", err)
	}
}
