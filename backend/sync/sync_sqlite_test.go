package sync

import (
	"errors"
	"io/fs"
	"testing"
	"time"
)

type stubSyncStore struct {
	blob string
	raw  []byte
	err  error
}

func (s stubSyncStore) BlobName() string               { return s.blob }
func (s stubSyncStore) ExportPlain() ([]byte, error)   { return s.raw, s.err }
func (s stubSyncStore) ImportPlain(raw []byte) error   { return nil }

func TestSyncService_IsLocalEmptyWithSQLiteStores(t *testing.T) {
	emptyDir := t.TempDir()

	// 1. Non-empty wired store must report isLocalEmpty=false even when dataDir
	// has zero flat .json files (SQLite storage).
	svc := &SyncService{
		dataDir: emptyDir,
		stores: []SyncableStore{
			stubSyncStore{blob: "connections.json", raw: []byte(`{"connections":[{"id":"c1"}]}`)},
			stubSyncStore{blob: "settings.json", err: fs.ErrNotExist},
		},
	}
	if svc.isLocalEmpty([]string{"connections.json", "settings.json"}) {
		t.Fatal("isLocalEmpty must be false when wired SQLite store has data")
	}

	// 2. All wired stores missing or empty wrappers ({} / []) -> empty.
	svcEmpty := &SyncService{
		dataDir: emptyDir,
		stores: []SyncableStore{
			stubSyncStore{blob: "connections.json", err: fs.ErrNotExist},
			stubSyncStore{blob: "favorites.json", raw: []byte(`[]`)},
			stubSyncStore{blob: "settings.json", raw: []byte(`{}`)},
		},
	}
	if !svcEmpty.isLocalEmpty([]string{"connections.json", "favorites.json", "settings.json"}) {
		t.Fatal("isLocalEmpty must be true when all wired stores are absent or empty")
	}

	// 3. Read/decrypt error must fail safe (not treated as empty).
	svcErr := &SyncService{
		dataDir: emptyDir,
		stores: []SyncableStore{
			stubSyncStore{blob: "connections.json", err: errors.New("locked")},
		},
	}
	if svcErr.isLocalEmpty([]string{"connections.json"}) {
		t.Fatal("isLocalEmpty must be false when ExportPlain fails")
	}
}

func TestSyncService_LocalConfigModTimeCallback(t *testing.T) {
	want := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	svc := &SyncService{dataDir: t.TempDir()}
	svc.SetLocalModTimeFunc(func(files []string) time.Time {
		if len(files) != 1 || files[0] != "connections.json" {
			t.Fatalf("unexpected files arg: %v", files)
		}
		return want
	})
	if got := svc.localConfigModTime([]string{"connections.json"}); !got.Equal(want) {
		t.Fatalf("localConfigModTime = %v, want %v", got, want)
	}
}
