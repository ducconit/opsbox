package store

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ys-ll/uniterm/backend/credentials"
	"github.com/ys-ll/uniterm/backend/session"
)

type memTestKeychain struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemTestKeychain() *memTestKeychain {
	return &memTestKeychain{data: make(map[string]string)}
}

func (m *memTestKeychain) Get(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.data[key]
	if !ok {
		return "", credentials.ErrKeychainNotFound
	}
	return v, nil
}

func (m *memTestKeychain) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.data[key] = value
	return nil
}

func (m *memTestKeychain) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

func (m *memTestKeychain) List() ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.data))
	for k := range m.data {
		out = append(out, k)
	}
	return out, nil
}

func TestSQLite_FreshCRUDAllStoresAndPerms(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	cipher := fakeCipherStore{}

	cs, err := NewConnectionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cs.SetPasswordStore(cipher)
	if err := cs.Save(session.ConnectionStoreData{
		Connections: []session.ConnectionConfig{{ID: "c1", Name: "srv", Type: "ssh", AuthType: "password", Password: "pw1"}},
	}); err != nil {
		t.Fatalf("ConnectionStore.Save: %v", err)
	}

	is, err := NewIdentityStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	is.SetPasswordStore(cipher)
	if err := is.Save(session.IdentityStoreData{
		Identities: []session.Identity{{ID: "i1", Name: "id1", Password: "pw2"}},
	}); err != nil {
		t.Fatalf("IdentityStore.Save: %v", err)
	}

	ps, err := NewProxyStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ps.SetPasswordStore(cipher)
	if err := ps.Save(session.ProxyStoreData{
		Proxies: []session.Proxy{{ID: "p1", Name: "px", Kind: "socks5", Host: "127.0.0.1", Port: 1080, Pass: "pw3"}},
	}); err != nil {
		t.Fatalf("ProxyStore.Save: %v", err)
	}

	ts := NewTunnelStore(dir)
	ts.SetPasswordStore(cipher)
	if err := ts.Save(session.TunnelStoreData{
		Version: 1,
		Tunnels: []session.Tunnel{{ID: "t1", Name: "tun", ListenPort: 8080, Upstream: &session.SocksProxy{Host: "h", Port: 1080, Pass: "pw4"}}},
	}); err != nil {
		t.Fatalf("TunnelStore.Save: %v", err)
	}

	ss := &SettingsStore{configDir: dir}
	ss.SetPasswordStore(cipher)
	if err := ss.Save(defaultSettings()); err != nil {
		t.Fatalf("SettingsStore.Save: %v", err)
	}

	acs, err := NewAIConfigStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	acs.SetPasswordStore(cipher)
	if err := acs.Save(AIStoreData{Models: []AIModelConfig{{ID: "m1", APIKey: "sk-1"}}}); err != nil {
		t.Fatalf("AIConfigStore.Save: %v", err)
	}

	ls := NewLocalStateStore(dir)
	state := defaultLocalState()
	state.SidebarWidth = 280
	if err := ls.Save(state); err != nil {
		t.Fatalf("LocalStateStore.Save: %v", err)
	}

	ms := NewMCPClientStore(dir)
	ms.SetPasswordStore(cipher)
	if err := ms.Save([]MCPClientConfig{{Name: "mc1", Transport: MCPTransportStdio, Command: "npx", Env: map[string]string{"TOKEN": "tok1"}}}); err != nil {
		t.Fatalf("MCPClientStore.Save: %v", err)
	}

	fs := NewFavoriteStore(dir)
	if err := fs.Save([]string{"c1"}); err != nil {
		t.Fatalf("FavoriteStore.Save: %v", err)
	}

	rs := NewRecentStore(dir)
	defer rs.Close()
	if err := rs.Record("c1"); err != nil {
		t.Fatalf("RecentStore.Record: %v", err)
	}
	if err := rs.Flush(); err != nil {
		t.Fatalf("RecentStore.Flush: %v", err)
	}

	ns := NewNotesStore(dir)
	if err := ns.Save(NotesData{Version: 1, Notes: []Note{{ID: "n1", Title: "Note", Content: "Hello"}}}); err != nil {
		t.Fatalf("NotesStore.Save: %v", err)
	}

	qs := NewQuickCommandsStore(dir)
	if err := qs.Save(QuickCommandData{Version: 1, Commands: []QuickCommand{{ID: "q1", Name: "top", Command: "top"}}}); err != nil {
		t.Fatalf("QuickCommandsStore.Save: %v", err)
	}

	hs := NewTerminalHistoryStore(dir)
	defer hs.Close()
	if err := hs.Save([]HistoryEntry{{ID: "h1", Command: "uname -a"}}); err != nil {
		t.Fatalf("TerminalHistoryStore.Save: %v", err)
	}
	if err := hs.Flush(); err != nil {
		t.Fatalf("TerminalHistoryStore.Flush: %v", err)
	}

	ais, err := NewAISessionStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ais.Save(AISessionData{Sessions: []AISessionEntry{{ID: "s1", Name: "Chat"}}}); err != nil {
		t.Fatalf("AISessionStore.Save: %v", err)
	}

	// Verify opsbox.db exists with 0600 perms and WAL mode, schema v1.
	dbPath := dbPathFor(dir)
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat opsbox.db: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("opsbox.db perms = %#o, want 0600", perm)
	}
	db, ok, err := openDBIfExists(dir)
	if err != nil || !ok {
		t.Fatalf("openDBIfExists: ok=%v err=%v", ok, err)
	}
	var journalMode string
	if err := db.QueryRow(`PRAGMA journal_mode;`).Scan(&journalMode); err != nil || strings.ToLower(journalMode) != "wal" {
		t.Errorf("journal_mode = %q (err=%v), want wal", journalMode, err)
	}
	var userVer int
	if err := db.QueryRow(`PRAGMA user_version;`).Scan(&userVer); err != nil || userVer != sqliteSchemaVersion {
		t.Errorf("user_version = %d (err=%v), want %d", userVer, err, sqliteSchemaVersion)
	}

	// Zero legacy JSON config files or ai-sessions dirs should exist on disk.
	legacyNames := []string{
		"connections.json", "identities.json", "proxies.json", "tunnels.json",
		"settings.json", "ai.json", "local_state.json", "mcp_clients.json",
		"favorites.json", "recent.json", "notes.json", "quickCommands.json",
		"terminal-history.json", "ai-sessions.json", "ai-sessions",
	}
	for _, name := range legacyNames {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected legacy file/dir created on fresh SQLite store: %s (err=%v)", name, err)
		}
	}
}

func TestSQLite_NoSideEffectOnEmptyReadAndProbe(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	if exists, err := BlobExists(dir, "connections.json"); err != nil || exists {
		t.Fatalf("BlobExists: exists=%v err=%v", exists, err)
	}
	if _, err := ReadRawBlob(dir, "settings.json"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ReadRawBlob on empty dir: %v", err)
	}
	acs, err := NewAIConfigStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if acs.Exists() {
		t.Fatal("AIConfigStore.Exists reported true on empty dir")
	}
	hs := NewTerminalHistoryStore(dir)
	defer hs.Close()
	if _, err := hs.Load(); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.Search("anything", 10); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(dbPathFor(dir)); !os.IsNotExist(err) {
		t.Fatalf("read-only probes must NOT create opsbox.db, stat err=%v", err)
	}
}

func TestSQLite_LegacyMigrationAndCleanup(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	cipher := fakeCipherStore{}
	encPW, _ := cipher.Encrypt("legacy-pw")
	encAK, _ := cipher.Encrypt("legacy-ak")

	// Seed legacy flat files on disk.
	if err := os.WriteFile(filepath.Join(dir, "connections.json"),
		[]byte(fmt.Sprintf(`{"groups":[],"connections":[{"id":"c1","type":"ssh","authType":"password","password":%q}]}`, encPW)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ai.json"),
		[]byte(fmt.Sprintf(`{"models":[{"id":"m1","apiKey":%q}]}`, encAK)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "terminal-history.json"),
		[]byte(`{"entries":[{"id":"h1","command":"git status"},{"id":"h2","command":"docker ps"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	shardDir := filepath.Join(dir, "ai-sessions")
	if err := os.MkdirAll(shardDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shardDir, "s1.json"),
		[]byte(`{"id":"s1","name":"FromShard","createdAt":10,"updatedAt":20,"messages":[]}`), 0600); err != nil {
		t.Fatal(err)
	}

	cs, _ := NewConnectionStore(dir)
	cs.SetPasswordStore(cipher)
	cData, err := cs.Load()
	if err != nil || len(cData.Connections) != 1 || cData.Connections[0].Password != "legacy-pw" {
		t.Fatalf("ConnectionStore migration failed: %+v err=%v", cData, err)
	}

	acs, _ := NewAIConfigStore(dir)
	acs.SetPasswordStore(cipher)
	if !acs.Exists() {
		t.Fatal("AIConfigStore.Exists should return true for legacy ai.json")
	}
	aData, err := acs.Load()
	if err != nil || len(aData.Models) != 1 || aData.Models[0].APIKey != "legacy-ak" {
		t.Fatalf("AIConfigStore migration failed: %+v err=%v", aData, err)
	}

	hs := NewTerminalHistoryStore(dir)
	defer hs.Close()
	hData, err := hs.Load()
	if err != nil || len(hData) != 2 || hData[1].Command != "docker ps" {
		t.Fatalf("TerminalHistoryStore migration failed: %+v err=%v", hData, err)
	}

	ais, _ := NewAISessionStore(dir)
	sData, err := ais.Load()
	if err != nil || len(sData.Sessions) != 1 || sData.Sessions[0].Name != "FromShard" {
		t.Fatalf("AISessionStore shard migration failed: %+v err=%v", sData, err)
	}

	// All migrated legacy files & empty shard dir must be deleted after commit.
	for _, p := range []string{"connections.json", "ai.json", "terminal-history.json", "ai-sessions"} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Errorf("migrated legacy %s still present on disk (err=%v)", p, err)
		}
	}
}

func TestSQLite_CorruptLegacyQuarantinePreservesValidSiblings(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	// Corrupt terminal history
	if err := os.WriteFile(filepath.Join(dir, terminalHistoryFileName), []byte("{corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	hs := NewTerminalHistoryStore(dir)
	defer hs.Close()
	entries, err := hs.Load()
	if err != nil || len(entries) != 0 {
		t.Fatalf("Load corrupt history: len=%d err=%v", len(entries), err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, terminalHistoryFileName+".corrupt-*"))
	if len(matches) != 1 {
		t.Errorf("expected quarantined terminal-history, got %v", matches)
	}

	// Mixed valid + corrupt ai-session shards
	shardDir := filepath.Join(dir, aiSessionDirName)
	if err := os.MkdirAll(shardDir, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(shardDir, "good.json"), []byte(`{"id":"good","name":"Good"}`), 0600)
	_ = os.WriteFile(filepath.Join(shardDir, "bad.json"), []byte(`{not json`), 0600)

	ais, _ := NewAISessionStore(dir)
	got, err := ais.Load()
	if err != nil || len(got.Sessions) != 1 || got.Sessions[0].ID != "good" {
		t.Fatalf("mixed shard migration: %+v err=%v", got, err)
	}
	badQuarantined, _ := filepath.Glob(filepath.Join(shardDir, "bad.json.corrupt-*"))
	if len(badQuarantined) != 1 {
		t.Errorf("expected bad shard quarantined, got %v", badQuarantined)
	}
}

func TestSQLite_TerminalHistorySearchFTS5AndFallback(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	hs := NewTerminalHistoryStore(dir)
	defer hs.Close()

	err := hs.Save([]HistoryEntry{
		{ID: "1", Command: "kubectl get pods -n production"},
		{ID: "2", Command: "docker compose up -d --build"},
		{ID: "3", Command: "ps aux | grep nginx && echo ok"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Search must flush debounced entries automatically.
	res, err := hs.Search("dock comp", 10)
	if err != nil {
		t.Fatalf("Search FTS5 prefix: %v", err)
	}
	if len(res) != 1 || res[0].ID != "2" {
		t.Fatalf("Search FTS5 got %+v, want [id=2]", res)
	}

	// Punctuation / operator query triggers safe LIKE fallback.
	resOp, err := hs.Search("| grep", 10)
	if err != nil {
		t.Fatalf("Search operator fallback: %v", err)
	}
	if len(resOp) != 1 || resOp[0].ID != "3" {
		t.Fatalf("Search operator fallback got %+v, want [id=3]", resOp)
	}

	// Empty query returns newest first.
	all, err := hs.Search("   ", 2)
	if err != nil || len(all) != 2 || all[0].ID != "3" {
		t.Fatalf("Search empty limit=2 got %+v err=%v", all, err)
	}
}

func TestSQLite_ClearAllSecretFieldsInDB(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	blobs := map[string]string{
		"connections.json":   `{"name":"keep","connections":[{"id":"c1","password":"enc:v1:aaa","keyContent":"enc:v1:bbb","totpSecret":"enc:v1:ccc"}]}`,
		"identities.json":    `{"identities":[{"id":"i1","password":"enc:v1:ddd","keyContent":"enc:v1:eee"}]}`,
		"proxies.json":       `{"proxies":[{"id":"p1","pass":"enc:v1:fff"}]}`,
		"tunnels.json":       `{"tunnels":[{"id":"t1","upstream":{"pass":"enc:v1:ggg"}}]}`,
		"ai.json":            `{"models":[{"id":"m1","apiKey":"enc:v1:hhh"}]}`,
		"mcp_clients.json":   `{"clients":[{"name":"m","headers":{"Auth":"enc:v1:iii"},"env":{"K":"enc:v1:jjj"}}]}`,
		"sync-keychain.json": `{"version":1,"entries":{"git_token":"enc:v1:kkk"}}`,
		"settings.json":      `{"theme":"dark","ai":{"models":[{"id":"m2","apiKey":"enc:v1:lll"}]}}`,
	}
	for name, body := range blobs {
		if err := WriteRawBlob(dir, name, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}

	ClearAllSecretFields(dir)

	for name := range blobs {
		raw, err := ReadRawBlob(dir, name)
		if err != nil {
			t.Fatalf("ReadRawBlob(%s): %v", name, err)
		}
		if bytes.Contains(raw, []byte("enc:v1:")) {
			t.Errorf("%s in opsbox.db still contains ciphertext: %s", name, raw)
		}
	}
}

func TestSQLite_CredentialsBlobReaderIntegration(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	kc := newMemTestKeychain()
	cred := credentials.New(dir, kc)
	files := make([]string, 0, len(SecretFiles))
	for _, sf := range SecretFiles {
		files = append(files, sf.File)
	}
	cred.SetSecretFiles(files)
	cred.SetBlobReader(func(name string) ([]byte, error) {
		return ReadRawBlob(dir, name)
	})

	if err := cred.Setup(credentials.ModeMasterPassword, "master-123"); err != nil {
		t.Fatalf("Setup: %v", err)
	}

	cs, _ := NewConnectionStore(dir)
	cs.SetPasswordStore(cred)
	if err := cs.Save(session.ConnectionStoreData{
		Connections: []session.ConnectionConfig{{ID: "c1", Type: "ssh", AuthType: "password", Password: "db-secret"}},
	}); err != nil {
		t.Fatalf("Save encrypted connection: %v", err)
	}

	// Simulate fresh restart without OS keychain cache: AutoUnlock loads meta
	// (locked because no keychain entry), ExistingSecrets & verifyKey read
	// ciphertext directly out of opsbox.db via BlobReader.
	cred2 := credentials.New(dir, newMemTestKeychain())
	cred2.SetSecretFiles(files)
	cred2.SetBlobReader(func(name string) ([]byte, error) {
		return ReadRawBlob(dir, name)
	})
	_ = cred2.AutoUnlock()

	st := cred2.Status()
	if st.ExistingSecrets != 1 {
		t.Fatalf("ExistingSecrets = %d, want 1 from opsbox.db", st.ExistingSecrets)
	}
	if err := cred2.Unlock("wrong-pw"); !errors.Is(err, credentials.ErrWrongMasterPassword) {
		t.Fatalf("Unlock wrong password = %v, want ErrWrongMasterPassword", err)
	}
	if err := cred2.Unlock("master-123"); err != nil {
		t.Fatalf("Unlock right password = %v", err)
	}

	// Even with metadata wiped, Setup on a dir containing ciphertext in opsbox.db must refuse.
	_ = os.Remove(credentials.MetaPath(dir))
	cred3 := credentials.New(dir, newMemTestKeychain())
	cred3.SetSecretFiles(files)
	cred3.SetBlobReader(func(name string) ([]byte, error) {
		return ReadRawBlob(dir, name)
	})
	if err := cred3.Setup(credentials.ModeMasterPassword, "new-pw"); err == nil {
		t.Fatal("Setup should refuse when ciphertext exists in opsbox.db")
	}
}

func TestSQLite_CloseDBCheckpointAndConcurrentAccess(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	fs := NewFavoriteStore(dir)
	ls := NewLocalStateStore(dir)
	ns := NewNotesStore(dir)

	var wg sync.WaitGroup
	errCh := make(chan error, 30)
	for i := 0; i < 10; i++ {
		wg.Add(3)
		go func(idx int) {
			defer wg.Done()
			if err := fs.Save([]string{fmt.Sprintf("fav-%d", idx)}); err != nil {
				errCh <- err
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			st := defaultLocalState()
			st.SidebarWidth = 200 + idx
			if err := ls.Save(st); err != nil {
				errCh <- err
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			if err := ns.Save(NotesData{Version: 1, Notes: []Note{{ID: fmt.Sprintf("n%d", idx), Title: "t"}}}); err != nil {
				errCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent SQLite write failed: %v", err)
	}

	if err := CloseDB(dir); err != nil {
		t.Fatalf("CloseDB: %v", err)
	}

	// Reopen and confirm data survived checkpoint cleanly.
	fs2 := NewFavoriteStore(dir)
	got, err := fs2.Load()
	if err != nil || len(got) != 1 {
		t.Fatalf("reopen FavoriteStore after CloseDB: got=%v err=%v", got, err)
	}
}

func TestSQLite_SkillsAndCommandsUseRootDBAndExportWhenEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	// Seed legacy prefs in subdirs (<dir>/skills/skills.json, <dir>/commands/commands.json)
	if err := os.MkdirAll(filepath.Join(dir, skillsDirName), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, commandsDirName), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, skillsDirName, skillPrefsFile),
		[]byte(`{"version":1,"prefs":[{"name":"alpha","origin":"imported","enabled":false,"sortOrder":1}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, commandsDirName, commandPrefsFile),
		[]byte(`{"version":1,"prefs":[{"name":"beta","enabled":false,"sortOrder":2}]}`), 0600); err != nil {
		t.Fatal(err)
	}

	ss := NewSkillsStore(dir)
	sprefs, err := ss.loadPrefs()
	if err != nil || len(sprefs.Prefs) != 1 || sprefs.Prefs[0].Name != "alpha" {
		t.Fatalf("SkillsStore legacy loadPrefs: %+v err=%v", sprefs, err)
	}
	// Must migrate into root opsbox.db and remove legacy subdir file; never create skills/opsbox.db
	if _, err := os.Stat(filepath.Join(dir, skillsDirName, DBFileName)); !os.IsNotExist(err) {
		t.Fatalf("unexpected subdir DB created under skills/: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, skillsDirName, skillPrefsFile)); !os.IsNotExist(err) {
		t.Fatalf("legacy skills/skills.json not cleaned up: err=%v", err)
	}
	if _, err := ReadRawBlob(dir, skillPrefsFile); err != nil {
		t.Fatalf("skills.json not stored in root opsbox.db: %v", err)
	}
	if _, err := ss.ExportPlain(); err != nil {
		t.Fatalf("SkillsStore.ExportPlain with 0 skill dirs failed: err=%v", err)
	}

	cs := NewCommandsStore(dir)
	cprefs, err := cs.loadPrefs()
	if err != nil || len(cprefs.Prefs) != 1 || cprefs.Prefs[0].Name != "beta" {
		t.Fatalf("CommandsStore legacy loadPrefs: %+v err=%v", cprefs, err)
	}
	if _, err := os.Stat(filepath.Join(dir, commandsDirName, DBFileName)); !os.IsNotExist(err) {
		t.Fatalf("unexpected subdir DB created under commands/: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, commandsDirName, commandPrefsFile)); !os.IsNotExist(err) {
		t.Fatalf("legacy commands/commands.json not cleaned up: err=%v", err)
	}
	if _, err := ReadRawBlob(dir, commandPrefsFile); err != nil {
		t.Fatalf("commands.json not stored in root opsbox.db: %v", err)
	}
	if _, err := cs.ExportPlain(); err != nil {
		t.Fatalf("CommandsStore.ExportPlain with 0 .md files failed: err=%v", err)
	}
}

func TestSQLite_TerminalHistoryDowngradeThenUpgradePreservesLegacyFile(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	hs := NewTerminalHistoryStore(dir)
	defer hs.Close()
	if err := hs.Save([]HistoryEntry{{ID: "old-1", Command: "ls"}}); err != nil {
		t.Fatal(err)
	}
	if err := hs.Flush(); err != nil {
		t.Fatal(err)
	}

	// Simulate user downgrading to legacy build and recording newer commands on disk.
	if err := os.WriteFile(filepath.Join(dir, terminalHistoryFileName),
		[]byte(`{"entries":[{"id":"downgraded-1","command":"htop"}]}`), 0600); err != nil {
		t.Fatal(err)
	}

	got, err := hs.Load()
	if err != nil || len(got) != 1 || got[0].ID != "downgraded-1" {
		t.Fatalf("downgrade-then-upgrade legacy file dropped: got=%+v err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, terminalHistoryFileName)); !os.IsNotExist(err) {
		t.Fatalf("legacy terminal-history.json should be cleaned up after re-import, err=%v", err)
	}
}

func TestSQLite_LatestBlobModTime(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { _ = CloseDB(dir) })

	if got := LatestBlobModTime(dir, []string{"connections.json", "settings.json"}); !got.IsZero() {
		t.Fatalf("expected zero time on empty dir, got %v", got)
	}
	if _, err := os.Stat(dbPathFor(dir)); !os.IsNotExist(err) {
		t.Fatalf("LatestBlobModTime must not create opsbox.db on empty dir")
	}
	if err := WriteRawBlob(dir, "connections.json", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := LatestBlobModTime(dir, []string{"connections.json", "settings.json"}); got.IsZero() {
		t.Fatal("expected non-zero LatestBlobModTime after WriteRawBlob")
	}
}
