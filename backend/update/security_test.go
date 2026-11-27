package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestTarGz(t *testing.T, name string, data []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name: name,
		Mode: 0o755,
		Size: int64(len(data)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestDownloadFailsClosedWithoutChecksum(t *testing.T) {
	payload, _ := buildTestTarGz(t, "opsbox", []byte("fake-binary"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	t.Setenv("UNITERM_UPDATE_API_BASE", srv.URL)

	m := NewManager()
	for _, badSHA := range []string{"", "short", strings.Repeat("z", 64)} {
		_, err := m.Download([]UpdateAsset{{
			Name:   "opsbox-linux-amd64-v1.0.0.tar.gz",
			URL:    srv.URL + "/asset.tar.gz",
			SHA256: badSHA,
			Source: "github",
		}}, nil)
		if err == nil {
			t.Fatalf("Download with sha256=%q succeeded, want fail-closed error", badSHA)
		}
		if m.Pending() != nil {
			t.Fatalf("Pending() should remain nil on invalid checksum %q", badSHA)
		}
	}
}

func TestDownloadMismatchCleansStage(t *testing.T) {
	payload, _ := buildTestTarGz(t, "opsbox", []byte("fake-binary"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	t.Setenv("UNITERM_UPDATE_API_BASE", srv.URL)

	m := NewManager()
	_, err := m.Download([]UpdateAsset{{
		Name:   "opsbox-linux-amd64-v1.0.0.tar.gz",
		URL:    srv.URL + "/asset.tar.gz",
		SHA256: strings.Repeat("0", 64),
		Source: "github",
	}}, nil)
	if err == nil {
		t.Fatal("Download with mismatched sha256 succeeded, want error")
	}
	if m.Pending() != nil {
		t.Fatal("Pending() should be nil after sha256 mismatch")
	}
}

func TestValidateDownloadURL(t *testing.T) {
	t.Setenv("UNITERM_UPDATE_API_BASE", "")
	allowed := []string{
		"https://github.com/ducconit/opsbox/releases/download/v1.0.0/opsbox.tar.gz",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
		"https://release-assets.githubusercontent.com/abc",
	}
	for _, u := range allowed {
		if err := validateDownloadURL(u); err != nil {
			t.Errorf("validateDownloadURL(%q) = %v, want nil", u, err)
		}
	}

	rejected := []string{
		"http://github.com/ducconit/opsbox/releases/download/v1.0.0/opsbox.tar.gz",
		"https://evil.example.com/opsbox.tar.gz",
		"https://github.com.evil.com/opsbox.tar.gz",
		"https://user:pass@github.com/ducconit/opsbox/releases/download/v1.0.0/opsbox.tar.gz",
		"file:///etc/passwd",
	}
	for _, u := range rejected {
		if err := validateDownloadURL(u); err == nil {
			t.Errorf("validateDownloadURL(%q) = nil, want error", u)
		}
	}
}

func TestDownloadBlocksOffHostRedirect(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("evil"))
	}))
	defer evil.Close()

	payload, sum := buildTestTarGz(t, "opsbox", []byte("good"))
	_ = payload
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/evil.tar.gz", http.StatusFound)
	}))
	defer api.Close()
	t.Setenv("UNITERM_UPDATE_API_BASE", api.URL)

	m := NewManager()
	_, err := m.Download([]UpdateAsset{{
		Name:   "opsbox-linux-amd64-v1.0.0.tar.gz",
		URL:    api.URL + "/asset.tar.gz",
		SHA256: sum,
		Source: "github",
	}}, nil)
	if err == nil {
		t.Fatal("off-host redirect should be rejected")
	}
}

func TestApplyDetectsPostExtractionTamper(t *testing.T) {
	payload, sum := buildTestTarGz(t, "opsbox", []byte("clean-binary"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	t.Setenv("UNITERM_UPDATE_API_BASE", srv.URL)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	m := NewManager()
	pend, err := m.Download([]UpdateAsset{{
		Name:   "opsbox-linux-amd64-v1.0.0.tar.gz",
		URL:    srv.URL + "/asset.tar.gz",
		SHA256: sum,
		Source: "github",
	}}, nil)
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	defer m.Clear()

	if err := os.WriteFile(pend.NewBinary, []byte("tampered-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := applyBinary(pend.NewBinary, pend.BinarySHA256, nil); err == nil {
		t.Fatal("applyBinary should reject tampered extracted binary")
	}

	// Also verify staged package verification fails on tamper
	debPath := filepath.Join(t.TempDir(), "opsbox.deb")
	if err := os.WriteFile(debPath, []byte("tampered-deb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := verifyStagedFile(debPath, sum); err == nil {
		t.Fatal("verifyStagedFile should reject tampered package")
	}
}
