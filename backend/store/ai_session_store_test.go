package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// F-103: shard-based persistence must be a drop-in replacement for the legacy
// single-file format, including the one-time migration from ai-sessions.json.

func newAISessionStoreAt(t *testing.T, dir string) *AISessionStore {
	t.Helper()
	return &AISessionStore{configDir: dir}
}

func sampleAISessions() AISessionData {
	return AISessionData{
		Sessions: []AISessionEntry{
			{
				ID:        "sess-1",
				Name:      "first",
				CreatedAt: 1,
				UpdatedAt: 2,
				Messages:  []AIMessageEntry{{ID: "m1", Role: "user", Content: "hi"}},
			},
			{
				ID:        "sess-2",
				Name:      "second",
				CreatedAt: 3,
				UpdatedAt: 4,
				Messages:  []AIMessageEntry{{ID: "m2", Role: "assistant", Content: "hello"}},
			},
		},
		CurrentSessionID: "sess-1",
	}
}

func TestAISessionStore_SaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	want := sampleAISessions()
	if err := s.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Sessions) != len(want.Sessions) {
		t.Fatalf("session count: got %d want %d", len(got.Sessions), len(want.Sessions))
	}
	// Save iterates by index; preserve order.
	for i := range got.Sessions {
		if got.Sessions[i].ID != want.Sessions[i].ID {
			t.Errorf("session[%d].ID: got %q want %q", i, got.Sessions[i].ID, want.Sessions[i].ID)
		}
		if got.Sessions[i].Name != want.Sessions[i].Name {
			t.Errorf("session[%d].Name: got %q want %q", i, got.Sessions[i].Name, want.Sessions[i].Name)
		}
		if len(got.Sessions[i].Messages) != len(want.Sessions[i].Messages) {
			t.Errorf("session[%d].Messages: got %d want %d", i, len(got.Sessions[i].Messages), len(want.Sessions[i].Messages))
		}
	}
}

func TestAISessionStore_ContextCheckpointRoundTrip(t *testing.T) {
	s := newAISessionStoreAt(t, t.TempDir())
	want := sampleAISessions()
	want.Sessions[0].ContextSummary = &AIContextSummary{Version: 1, Content: "Goal: fix terminal", ThroughMessageID: "m1", CreatedAt: 123}
	want.Sessions[0].Messages[0].ContextHeader = "PowerShell; C:/work"
	if err := s.Save(want); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.Sessions[0].ContextSummary == nil || *got.Sessions[0].ContextSummary != *want.Sessions[0].ContextSummary {
		t.Fatalf("checkpoint lost: %#v", got.Sessions[0].ContextSummary)
	}
	if got.Sessions[0].Messages[0].ContextHeader != "PowerShell; C:/work" {
		t.Fatal("environment header lost")
	}
	if got.Sessions[1].ContextSummary != nil {
		t.Fatal("legacy session must not gain a checkpoint")
	}
}

func TestAISessionStore_LoadNoDirReturnsEmpty(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load on empty dir: %v", err)
	}
	if len(got.Sessions) != 0 {
		t.Errorf("expected zero sessions, got %d", len(got.Sessions))
	}
}

func TestAISessionStore_ShardsArePerSession(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	want := sampleAISessions()
	if err := s.Save(want); err != nil {
		t.Fatalf("Save: %v", err)
	}

	db, ok, err := openDBIfExists(dir)
	if err != nil || !ok {
		t.Fatalf("expected opsbox.db to exist: ok=%v err=%v", ok, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_sessions`).Scan(&count); err != nil {
		t.Fatalf("count ai_sessions: %v", err)
	}
	if count != len(want.Sessions) {
		t.Errorf("ai_sessions count = %d, want %d", count, len(want.Sessions))
	}
	if _, err := os.Stat(filepath.Join(dir, aiSessionDirName)); !os.IsNotExist(err) {
		t.Errorf("legacy ai-sessions directory should not be created, err=%v", err)
	}
}

func TestAISessionStore_SaveRemovesOrphans(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	// Seed three sessions.
	full := AISessionData{Sessions: []AISessionEntry{
		{ID: "a", Name: "a"},
		{ID: "b", Name: "b"},
		{ID: "c", Name: "c"},
	}}
	if err := s.Save(full); err != nil {
		t.Fatalf("initial Save: %v", err)
	}

	// Save only "b" — "a" and "c" must be removed.
	trimmed := AISessionData{Sessions: []AISessionEntry{{ID: "b", Name: "b"}}}
	if err := s.Save(trimmed); err != nil {
		t.Fatalf("trimmed Save: %v", err)
	}

	db, _, err := openDBIfExists(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "c"} {
		var c int
		_ = db.QueryRow(`SELECT COUNT(*) FROM ai_sessions WHERE id = ?`, id).Scan(&c)
		if c != 0 {
			t.Errorf("orphan %s should be removed from ai_sessions", id)
		}
	}
	var kept int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_sessions WHERE id = 'b'`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("kept session missing from ai_sessions (kept=%d err=%v)", kept, err)
	}
}

// F-103: the legacy ai-sessions.json file must be migrated to SQLite on first
// Load. The migration is idempotent — running it a second time must not
// duplicate rows or re-create the legacy file.
func TestAISessionStore_MigrateLegacyToShards(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	want := sampleAISessions()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal legacy: %v", err)
	}
	legacyPath := filepath.Join(dir, aiSessionFileName)
	if err := os.WriteFile(legacyPath, raw, 0600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Sessions) != len(want.Sessions) {
		t.Fatalf("session count: got %d want %d", len(got.Sessions), len(want.Sessions))
	}
	for i := range got.Sessions {
		if got.Sessions[i].ID != want.Sessions[i].ID {
			t.Errorf("session[%d].ID: got %q want %q", i, got.Sessions[i].ID, want.Sessions[i].ID)
		}
	}

	// Legacy file must be gone.
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Errorf("legacy file should be removed, got err=%v", err)
	}
	db, ok, err := openDBIfExists(dir)
	if err != nil || !ok {
		t.Fatalf("opsbox.db missing: ok=%v err=%v", ok, err)
	}
	for _, sess := range want.Sessions {
		var c int
		_ = db.QueryRow(`SELECT COUNT(*) FROM ai_sessions WHERE id = ?`, sess.ID).Scan(&c)
		if c != 1 {
			t.Errorf("missing migrated row %s", sess.ID)
		}
	}
}

// F-103: idempotency — calling Load twice on the same dir must produce the
// same data and must not multiply rows or re-introduce the legacy file.
func TestAISessionStore_MigrationIdempotent(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	want := sampleAISessions()
	raw, _ := json.Marshal(want)
	legacyPath := filepath.Join(dir, aiSessionFileName)
	if err := os.WriteFile(legacyPath, raw, 0600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}

	first, err := s.Load()
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	second, err := s.Load()
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}

	if len(first.Sessions) != len(second.Sessions) {
		t.Errorf("session count differs: first=%d second=%d", len(first.Sessions), len(second.Sessions))
	}

	db, _, err := openDBIfExists(dir)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM ai_sessions`).Scan(&count); err != nil {
		t.Fatalf("count ai_sessions: %v", err)
	}
	if count != len(want.Sessions) {
		t.Errorf("row count after idempotent load: got %d want %d", count, len(want.Sessions))
	}
}

// F-103: reversibility — if the legacy file is re-introduced (e.g. user
// downgrade) after a successful migration, re-running Load must recover the
// data into SQLite and remove the legacy file again.
func TestAISessionStore_MigrationReversible(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	original := sampleAISessions()
	raw, _ := json.Marshal(original)

	// First migration: legacy -> SQLite.
	if err := os.WriteFile(filepath.Join(dir, aiSessionFileName), raw, 0600); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	if _, err := s.Load(); err != nil {
		t.Fatalf("first Load: %v", err)
	}

	// User downgrades then upgrades: legacy file comes back with the same content.
	if err := os.WriteFile(filepath.Join(dir, aiSessionFileName), raw, 0600); err != nil {
		t.Fatalf("re-write legacy: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if len(got.Sessions) != len(original.Sessions) {
		t.Errorf("session count after re-migration: got %d want %d", len(got.Sessions), len(original.Sessions))
	}
	if _, err := os.Stat(filepath.Join(dir, aiSessionFileName)); !os.IsNotExist(err) {
		t.Errorf("legacy file should be removed again, got err=%v", err)
	}

	db, _, err := openDBIfExists(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, sess := range original.Sessions {
		var payload []byte
		if err := db.QueryRow(`SELECT payload FROM ai_sessions WHERE id = ?`, sess.ID).Scan(&payload); err != nil {
			t.Errorf("missing session %s in db: %v", sess.ID, err)
			continue
		}
		var roundtripped AISessionEntry
		if err := json.Unmarshal(payload, &roundtripped); err != nil {
			t.Errorf("unmarshal session %s: %v", sess.ID, err)
			continue
		}
		if roundtripped.ID != sess.ID || roundtripped.Name != sess.Name {
			t.Errorf("session %s: got {%s,%s} want {%s,%s}", sess.ID,
				roundtripped.ID, roundtripped.Name, sess.ID, sess.Name)
		}
	}
}

// F-103: a corrupt legacy file must be quarantined, not crash the load path,
// and must not leak into shards.
func TestAISessionStore_CorruptLegacyQuarantined(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	legacyPath := filepath.Join(dir, aiSessionFileName)
	if err := os.WriteFile(legacyPath, []byte("not json"), 0600); err != nil {
		t.Fatalf("write corrupt legacy: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Sessions) != 0 {
		t.Errorf("expected no sessions, got %d", len(got.Sessions))
	}

	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Errorf("corrupt legacy file should be quarantined (renamed away), err=%v", err)
	}
	corruptMatches, _ := filepath.Glob(filepath.Join(dir, aiSessionFileName+".corrupt-*"))
	if len(corruptMatches) == 0 {
		t.Errorf("expected quarantined legacy file (.corrupt-*), found none")
	}
	if _, err := os.Stat(filepath.Join(dir, aiSessionDirName)); !os.IsNotExist(err) {
		t.Errorf("shard dir should not exist for empty corrupt legacy, err=%v", err)
	}
}

// F-103: a legacy file with zero sessions must be removed without leaving
// empty shards behind.
func TestAISessionStore_EmptyLegacyRemoved(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	empty := AISessionData{Sessions: []AISessionEntry{}}
	raw, _ := json.Marshal(empty)
	if err := os.WriteFile(filepath.Join(dir, aiSessionFileName), raw, 0600); err != nil {
		t.Fatalf("write empty legacy: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Sessions) != 0 {
		t.Errorf("expected no sessions, got %d", len(got.Sessions))
	}
	if _, err := os.Stat(filepath.Join(dir, aiSessionFileName)); !os.IsNotExist(err) {
		t.Errorf("empty legacy file should be removed, err=%v", err)
	}
	shardDir := filepath.Join(dir, aiSessionDirName)
	if _, err := os.Stat(shardDir); !os.IsNotExist(err) {
		t.Errorf("shard dir should not exist for empty legacy, err=%v", err)
	}
}

// F-103: Save must skip sessions with empty IDs (defensive — UUIDs are
// always set in practice) rather than writing junk shard files.
func TestAISessionStore_SaveSkipsEmptyID(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	data := AISessionData{Sessions: []AISessionEntry{
		{ID: "", Name: "should be dropped"},
		{ID: "real", Name: "real one"},
	}}
	if err := s.Save(data); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := s.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Sessions) != 1 || got.Sessions[0].ID != "real" {
		t.Errorf("expected one session with ID=real, got %+v", got.Sessions)
	}
}

// F-103: shard filenames must use filepath.Base(id) to neutralise any
// traversal characters in the ID. The test verifies the on-disk layout.
func TestAISessionStore_ShardPathUsesBase(t *testing.T) {
	dir := t.TempDir()
	s := newAISessionStoreAt(t, dir)

	id := "../escape-attempt"
	data := AISessionData{Sessions: []AISessionEntry{{ID: id, Name: "x"}}}
	if err := s.Save(data); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// Parameterized SQLite rows must not write anything outside dir or inside ai-sessions/.
	if _, err := os.Stat(filepath.Join(dir, aiSessionDirName)); !os.IsNotExist(err) {
		t.Errorf("unexpected ai-sessions dir created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape-attempt.json")); !os.IsNotExist(err) {
		t.Errorf("traversal wrote outside dir: %v", err)
	}
	got, err := s.Load()
	if err != nil || len(got.Sessions) != 1 || got.Sessions[0].ID != id {
		t.Fatalf("roundtrip mismatch: %+v err=%v", got.Sessions, err)
	}
}
