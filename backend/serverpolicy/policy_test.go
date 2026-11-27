package serverpolicy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseAndAllowsFailClosed(t *testing.T) {
	// Default zero policy denies everything.
	var def Policy
	for _, g := range []Group{
		GroupLocalServices, GroupExternalEditor, GroupLocalFilesystem,
		GroupNativeDialogs, GroupMCPServer, GroupMCPClientProcess,
		GroupUpdate, GroupPacketCapture, GroupFirewall, GroupX11Desktop,
		GroupWorkerDocker, GroupAdmin,
	} {
		if def.Allows(g) {
			t.Errorf("default policy must deny %s", g)
		}
	}

	// Optional group without iAcceptRisk must be denied.
	p, err := Parse([]byte(`{"workerDocker": true, "mcpClientProcess": true}`))
	if err != nil {
		t.Fatalf("Parse valid JSON failed: %v", err)
	}
	if p.Allows(GroupWorkerDocker) || p.Allows(GroupMCPClientProcess) {
		t.Fatal("optional groups must remain denied when iAcceptRisk is false")
	}

	// With iAcceptRisk: true, opted-in groups allow while others remain denied.
	p, err = Parse([]byte(`{"workerDocker": true, "mcpClientProcess": true, "iAcceptRisk": true}`))
	if err != nil {
		t.Fatalf("Parse valid opt-in failed: %v", err)
	}
	if !p.Allows(GroupWorkerDocker) || !p.Allows(GroupMCPClientProcess) {
		t.Fatal("opted-in groups with iAcceptRisk should be allowed")
	}
	if p.Allows(GroupLocalServices) || p.Allows(GroupAdmin) {
		t.Fatal("non-opted-in and admin groups must remain denied")
	}

	// Strict schema checks.
	for _, bad := range []string{
		``,
		`[]`,
		`{"unknownKey": true}`,
		`{"admin": true, "iAcceptRisk": true}`,
		`{"workerDocker": "yes", "iAcceptRisk": true}`,
		`{"workerDocker": true} trailing`,
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", bad)
		}
	}
}

func TestLoadFromEnvPrecedenceAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	policyFile := filepath.Join(dir, "policy.json")
	if err := os.WriteFile(policyFile, []byte(`{"workerDocker": true, "iAcceptRisk": true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// File takes precedence over inline env.
	t.Setenv("UNITERM_SERVER_POLICY_FILE", policyFile)
	t.Setenv("UNITERM_SERVER_POLICY", `{"localServices": true, "iAcceptRisk": true}`)
	p, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv: %v", err)
	}
	if !p.Allows(GroupWorkerDocker) || p.Allows(GroupLocalServices) {
		t.Fatalf("unexpected policy precedence: %+v", p)
	}

	// Missing policy file fails closed even when inline env is valid.
	t.Setenv("UNITERM_SERVER_POLICY_FILE", filepath.Join(dir, "missing.json"))
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("missing UNITERM_SERVER_POLICY_FILE must return error")
	}

	// Malformed inline JSON fails closed.
	t.Setenv("UNITERM_SERVER_POLICY_FILE", "")
	t.Setenv("UNITERM_SERVER_POLICY", `{broken`)
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("malformed UNITERM_SERVER_POLICY must return error")
	}
}

func TestConfineLocalPath(t *testing.T) {
	base := t.TempDir()
	tenantHome := filepath.Join(base, "tenant-home")
	otherUser := filepath.Join(base, "other-user")
	if err := os.MkdirAll(filepath.Join(tenantHome, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherUser, 0o755); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(tenantHome, "sub", "key.pem")
	outsideFile := filepath.Join(otherUser, "secret.txt")
	if err := os.WriteFile(insideFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	roots := []string{tenantHome}

	if _, err := ConfineLocalPath("", roots); err == nil {
		t.Fatal("empty path must be denied")
	}
	if _, err := ConfineLocalPath(insideFile, roots); err != nil {
		t.Fatalf("inside file denied: %v", err)
	}
	// Non-existent destination inside tenantHome is allowed.
	if _, err := ConfineLocalPath(filepath.Join(tenantHome, "newdir", "export.utm"), roots); err != nil {
		t.Fatalf("new file inside tenantHome denied: %v", err)
	}
	// Traversal & sibling escape denied.
	if _, err := ConfineLocalPath(filepath.Join(tenantHome, "..", "other-user", "secret.txt"), roots); err == nil {
		t.Fatal(".. traversal outside tenantHome must be denied")
	}
	if _, err := ConfineLocalPath(outsideFile, roots); err == nil {
		t.Fatal("outside path must be denied")
	}

	// Symlink escape inside tenantHome must be denied.
	escapeLink := filepath.Join(tenantHome, "escape-link")
	if err := os.Symlink(outsideFile, escapeLink); err == nil {
		if _, err := ConfineLocalPath(escapeLink, roots); err == nil {
			t.Fatal("symlink pointing outside tenantHome must be denied")
		}
		escapeDir := filepath.Join(tenantHome, "escape-dir")
		if err := os.Symlink(otherUser, escapeDir); err == nil {
			if _, err := ConfineLocalPath(filepath.Join(escapeDir, "newfile.txt"), roots); err == nil {
				t.Fatal("new file through symlinked outside directory must be denied")
			}
		}
	}
}
