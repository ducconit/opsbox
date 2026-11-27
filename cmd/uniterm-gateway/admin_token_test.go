package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestGatewayWorkerProxyStripsAdminToken(t *testing.T) {
	var seenWorkerToken, seenAdminToken string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenWorkerToken = r.Header.Get("X-Uniterm-Worker-Token")
		seenAdminToken = r.Header.Get("X-Uniterm-Admin-Token")
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	targetURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	proxy := newWorkerReverseProxy(targetURL, "expected-worker-token")

	req := httptest.NewRequest(http.MethodPost, "http://gateway.local/api/web/credentials/reset", nil)
	req.Header.Set("X-Uniterm-Worker-Token", "spoofed-worker-token")
	req.Header.Set("X-Uniterm-Admin-Token", "spoofed-admin-token")
	rec := httptest.NewRecorder()
	proxy.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status = %d, want 200", rec.Code)
	}
	if seenWorkerToken != "expected-worker-token" {
		t.Fatalf("upstream saw X-Uniterm-Worker-Token=%q, want expected-worker-token", seenWorkerToken)
	}
	if seenAdminToken != "" {
		t.Fatalf("upstream saw smuggled X-Uniterm-Admin-Token=%q, want empty", seenAdminToken)
	}
}

func TestGatewayPostToWorkerInjectsAdminToken(t *testing.T) {
	var seenWorkerToken, seenAdminToken string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenWorkerToken = r.Header.Get("X-Uniterm-Worker-Token")
		seenAdminToken = r.Header.Get("X-Uniterm-Admin-Token")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer upstream.Close()

	u, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatalf("parse port: %v", err)
	}

	gw := &MultiUserGateway{}
	inst := &WorkerInstance{
		Port:       port,
		token:      "gw-worker-token",
		adminToken: "gw-admin-token",
	}

	status, _, err := gw.postToWorker(inst, "/api/web/credentials/reset", []byte(`{}`))
	if err != nil {
		t.Fatalf("postToWorker failed: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("postToWorker status = %d, want 200", status)
	}
	if seenWorkerToken != "gw-worker-token" {
		t.Fatalf("worker token = %q, want gw-worker-token", seenWorkerToken)
	}
	if seenAdminToken != "gw-admin-token" {
		t.Fatalf("admin token = %q, want gw-admin-token", seenAdminToken)
	}
}
