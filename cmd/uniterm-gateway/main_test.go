package main

import (
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIsCompressibleAsset(t *testing.T) {
	cases := map[string]bool{
		"/assets/index-abc.js":   true,
		"/assets/index-abc.css":  true,
		"/assets/app.mjs":        true,
		"/assets/font.woff2":     false,
		"/assets/logo.png":       false,
		"/assets/mod.wasm":       false,
		"/index.html":            false,
		"/assets/../secret.json": true,
	}
	for p, want := range cases {
		if got := isCompressibleAsset(p); got != want {
			t.Errorf("isCompressibleAsset(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	cases := map[string]bool{
		"":                  false,
		"gzip":              true,
		"br, gzip":          true,
		"GZIP; q=1.0":       true,
		"gzip;q=0":          false,
		"br":                false,
		"deflate, gzip;q=0": false,
	}
	for header, want := range cases {
		req := httptest.NewRequest(http.MethodGet, "/assets/a.js", nil)
		if header != "" {
			req.Header.Set("Accept-Encoding", header)
		}
		if got := acceptsGzip(req); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestWorkerWaitReady(t *testing.T) {
	t.Run("ready", func(t *testing.T) {
		w := &WorkerInstance{Username: "alice", ready: make(chan struct{})}
		close(w.ready)
		got, err := w.waitReady()
		if err != nil || got != w {
			t.Fatalf("waitReady() = %v, %v", got, err)
		}
	})

	t.Run("spawn failed", func(t *testing.T) {
		wantErr := errors.New("boom")
		w := &WorkerInstance{Username: "alice", ready: make(chan struct{}), readyErr: wantErr}
		close(w.ready)
		if _, err := w.waitReady(); !errors.Is(err, wantErr) {
			t.Fatalf("waitReady() error = %v, want %v", err, wantErr)
		}
	})

	t.Run("process exited", func(t *testing.T) {
		w := &WorkerInstance{Username: "alice", ready: make(chan struct{}), done: make(chan struct{})}
		close(w.done)
		if _, err := w.waitReady(); !errors.Is(err, errWorkerExited) {
			t.Fatalf("waitReady() error = %v, want errWorkerExited", err)
		}
	})
}

func TestCompressibleAssets(t *testing.T) {
	body := strings.Repeat("console.log('uniterm');", 1000)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
	})
	handler := compressibleAssets(next)

	cases := []struct {
		name        string
		path        string
		method      string
		accept      string
		rangeHeader string
		wantGzip    bool
	}{
		{name: "gzip", path: "/assets/index.js", method: http.MethodGet, accept: "gzip, deflate", wantGzip: true},
		{name: "client does not accept gzip", path: "/assets/index.js", method: http.MethodGet, wantGzip: false},
		{name: "head passes through", path: "/assets/index.js", method: http.MethodHead, accept: "gzip", wantGzip: false},
		{name: "range passes through", path: "/assets/index.js", method: http.MethodGet, accept: "gzip", rangeHeader: "bytes=0-100", wantGzip: false},
		{name: "non-asset passes through", path: "/index.html", method: http.MethodGet, accept: "gzip", wantGzip: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.accept != "" {
				req.Header.Set("Accept-Encoding", tc.accept)
			}
			if tc.rangeHeader != "" {
				req.Header.Set("Range", tc.rangeHeader)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			gotGzip := rec.Header().Get("Content-Encoding") == "gzip"
			if gotGzip != tc.wantGzip {
				t.Fatalf("Content-Encoding = %q, want gzip=%v", rec.Header().Get("Content-Encoding"), tc.wantGzip)
			}
			if gotGzip && rec.Header().Get("Content-Length") != "" {
				t.Fatalf("Content-Length must be dropped for a compressed response")
			}

			payload := rec.Body.Bytes()
			if gotGzip {
				zr, err := gzip.NewReader(rec.Body)
				if err != nil {
					t.Fatalf("gzip.NewReader: %v", err)
				}
				payload, err = io.ReadAll(zr)
				if err != nil {
					t.Fatalf("read gzip body: %v", err)
				}
			}
			if string(payload) != body {
				t.Fatalf("body mismatch: got %d bytes", len(payload))
			}
		})
	}
}

func TestGatewayUsersSQLiteAndLegacyMigration(t *testing.T) {
	t.Run("fresh bootstrap persists to gateway.db without users.json", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("UNITERM_ADMIN_USER", "opsadmin")
		t.Setenv("UNITERM_ADMIN_PASSWORD", "supersecret-pass")

		gw, err := NewMultiUserGateway(dir, "/nonexistent-worker", time.Minute)
		if err != nil {
			t.Fatalf("NewMultiUserGateway: %v", err)
		}
		dbPath := filepath.Join(dir, "gateway", "gateway.db")
		info, err := os.Stat(dbPath)
		if err != nil {
			t.Fatalf("gateway.db missing: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("gateway.db perms = %#o, want 0600", info.Mode().Perm())
		}
		if _, err := os.Stat(filepath.Join(dir, "gateway", "users.json")); !os.IsNotExist(err) {
			t.Fatalf("users.json should not be created when using gateway.db, err=%v", err)
		}

		// Add another user and persist cleanly across restart.
		gw.usersMu.Lock()
		gw.users["alice"] = UserAccount{
			Username:     "alice",
			PasswordHash: hashPassword("alice-pass"),
			Role:         "user",
			CreatedAt:    time.Now().UTC(),
		}
		if err := gw.saveUsersLocked(); err != nil {
			gw.usersMu.Unlock()
			t.Fatalf("saveUsersLocked: %v", err)
		}
		gw.usersMu.Unlock()
		_ = gw.Close()

		gw2, err := NewMultiUserGateway(dir, "/nonexistent-worker", time.Minute)
		if err != nil {
			t.Fatalf("reopen NewMultiUserGateway: %v", err)
		}
		defer gw2.Close()
		if len(gw2.users) != 2 || gw2.users["opsadmin"].Role != "admin" || gw2.users["alice"].Role != "user" {
			t.Fatalf("restored users mismatch: %+v", gw2.users)
		}
	})

	t.Run("migrates legacy users.json into gateway.db and deletes legacy file", func(t *testing.T) {
		dir := t.TempDir()
		gwDir := filepath.Join(dir, "gateway")
		if err := os.MkdirAll(gwDir, 0o700); err != nil {
			t.Fatal(err)
		}
		legacyUsers := `[{"username":"legacyadmin","passwordHash":"` + hashPassword("pw") + `","role":"admin","createdAt":"2026-01-01T00:00:00Z"}]`
		legacyPath := filepath.Join(gwDir, "users.json")
		if err := os.WriteFile(legacyPath, []byte(legacyUsers), 0o600); err != nil {
			t.Fatal(err)
		}

		gw, err := NewMultiUserGateway(dir, "/nonexistent-worker", time.Minute)
		if err != nil {
			t.Fatalf("NewMultiUserGateway migration: %v", err)
		}
		defer gw.Close()

		if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
			t.Fatalf("legacy users.json should be removed after SQLite migration, err=%v", err)
		}
		if u, ok := gw.users["legacyadmin"]; !ok || u.Role != "admin" {
			t.Fatalf("migrated user missing: %+v", gw.users)
		}
	})
}
