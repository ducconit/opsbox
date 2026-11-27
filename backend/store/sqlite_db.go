package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// DBFileName is the single SQLite database file stored inside dataDir.
	DBFileName = "opsbox.db"

	sqliteSchemaVersion = 1
)

var (
	sqlitePoolMu sync.Mutex
	sqlitePool   = make(map[string]*sql.DB)
)

func canonicalDBDir(dir string) string {
	clean := filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return resolved
	}
	return clean
}

// dbPathFor returns the canonical opsbox.db path for dir.
func dbPathFor(dir string) string {
	return filepath.Join(canonicalDBDir(dir), DBFileName)
}

// openDB opens (or creates) opsbox.db inside dir, applies PRAGMA settings,
// runs idempotent schema initialization, and pools the connection by dir.
func openDB(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	key := canonicalDBDir(dir)

	sqlitePoolMu.Lock()
	defer sqlitePoolMu.Unlock()

	if db, ok := sqlitePool[key]; ok {
		return db, nil
	}

	dbPath := filepath.Join(key, DBFileName)
	// Ensure 0600 permissions before sql.Open creates/opens the file so there
	// is no umask permission window on initial creation.
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fmt.Errorf("create sqlite %s: %w", dbPath, err)
	}
	_ = f.Close()

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}

	// Single connection eliminates SQLITE_BUSY across concurrent goroutine writes.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := initSQLiteConnection(db, dbPath); err != nil {
		_ = db.Close()
		return nil, err
	}

	sqlitePool[key] = db
	return db, nil
}

// openDBIfExists returns a pooled or existing *sql.DB for dir without creating
// opsbox.db on disk when it does not yet exist.
func openDBIfExists(dir string) (*sql.DB, bool, error) {
	key := canonicalDBDir(dir)

	sqlitePoolMu.Lock()
	if db, ok := sqlitePool[key]; ok {
		sqlitePoolMu.Unlock()
		return db, true, nil
	}
	dbPath := filepath.Join(key, DBFileName)
	if _, err := os.Stat(dbPath); err != nil {
		sqlitePoolMu.Unlock()
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	sqlitePoolMu.Unlock()

	db, err := openDB(dir)
	if err != nil {
		return nil, false, err
	}
	return db, true, nil
}

func initSQLiteConnection(db *sql.DB, dbPath string) error {
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA foreign_keys = ON;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			return fmt.Errorf("sqlite %s: %w", p, err)
		}
	}

	if err := os.Chmod(dbPath, 0600); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("chmod %s: %w", dbPath, err)
	}

	var version int
	if err := db.QueryRow("PRAGMA user_version;").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version >= sqliteSchemaVersion {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin schema migration: %w", err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS config_blobs (
			name TEXT PRIMARY KEY,
			payload BLOB NOT NULL,
			updated_at INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS terminal_history (
			id TEXT PRIMARY KEY,
			command TEXT NOT NULL,
			timestamp INTEGER NOT NULL,
			connection_id TEXT NOT NULL DEFAULT '',
			connection_name TEXT NOT NULL DEFAULT '',
			count INTEGER NOT NULL DEFAULT 1,
			seq INTEGER NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_terminal_history_seq ON terminal_history(seq);`,
		`CREATE INDEX IF NOT EXISTS idx_terminal_history_ts ON terminal_history(timestamp DESC);`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS terminal_history_fts USING fts5(
			command,
			connection_name,
			content='terminal_history',
			content_rowid='rowid'
		);`,
		`CREATE TRIGGER IF NOT EXISTS terminal_history_ai AFTER INSERT ON terminal_history BEGIN
			INSERT INTO terminal_history_fts(rowid, command, connection_name)
			VALUES (new.rowid, new.command, new.connection_name);
		END;`,
		`CREATE TRIGGER IF NOT EXISTS terminal_history_ad AFTER DELETE ON terminal_history BEGIN
			INSERT INTO terminal_history_fts(terminal_history_fts, rowid, command, connection_name)
			VALUES ('delete', old.rowid, old.command, old.connection_name);
		END;`,
		`CREATE TRIGGER IF NOT EXISTS terminal_history_au AFTER UPDATE ON terminal_history BEGIN
			INSERT INTO terminal_history_fts(terminal_history_fts, rowid, command, connection_name)
			VALUES ('delete', old.rowid, old.command, old.connection_name);
			INSERT INTO terminal_history_fts(rowid, command, connection_name)
			VALUES (new.rowid, new.command, new.connection_name);
		END;`,
		`CREATE TABLE IF NOT EXISTS ai_sessions (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			created_at INTEGER NOT NULL DEFAULT 0,
			updated_at INTEGER NOT NULL DEFAULT 0,
			seq INTEGER NOT NULL DEFAULT 0,
			payload BLOB NOT NULL,
			content_hash TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_ai_sessions_updated ON ai_sessions(updated_at DESC);`,
		fmt.Sprintf("PRAGMA user_version = %d;", sqliteSchemaVersion),
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("init schema: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema: %w", err)
	}
	tx = nil
	return nil
}

// CloseDB checkpoints the WAL and closes the pooled SQLite connection for dir.
func CloseDB(dir string) error {
	key := canonicalDBDir(dir)

	sqlitePoolMu.Lock()
	defer sqlitePoolMu.Unlock()

	db, ok := sqlitePool[key]
	if !ok {
		return nil
	}
	delete(sqlitePool, key)
	_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
	return db.Close()
}

// CloseAllDBs checkpoints and closes every pooled SQLite connection.
func CloseAllDBs() {
	sqlitePoolMu.Lock()
	defer sqlitePoolMu.Unlock()

	for key, db := range sqlitePool {
		_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE);")
		_ = db.Close()
		delete(sqlitePool, key)
	}
}

func readConfigBlob(dir, name string) (raw []byte, fromDB bool, err error) {
	return readConfigBlobAt(dir, name, filepath.Join(dir, name))
}

func readConfigBlobAt(dir, name, legacyPath string) (raw []byte, fromDB bool, err error) {
	if legacyPath != "" {
		if raw, err := os.ReadFile(legacyPath); err == nil {
			return raw, false, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
	}

	db, ok, err := openDBIfExists(dir)
	if err != nil {
		return nil, false, err
	}
	if ok {
		var payload []byte
		err := db.QueryRow(`SELECT payload FROM config_blobs WHERE name = ?`, name).Scan(&payload)
		if err == nil {
			return payload, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, false, err
		}
	}

	return nil, false, os.ErrNotExist
}

// ReadRawBlob reads a named config blob from opsbox.db (or its legacy file if
// not yet migrated), returning os.ErrNotExist if absent. Does not create opsbox.db.
func ReadRawBlob(dir, name string) ([]byte, error) {
	raw, _, err := readConfigBlob(dir, name)
	return raw, err
}

// WriteRawBlob writes a named config blob into opsbox.db and removes any
// corresponding legacy JSON file after the SQLite transaction commits.
func WriteRawBlob(dir, name string, data []byte) error {
	return writeRawBlobAt(dir, name, filepath.Join(dir, name), data)
}

func writeRawBlobAt(dir, name, legacyPath string, data []byte) error {
	db, err := openDB(dir)
	if err != nil {
		return err
	}
	now := time.Now().UnixNano()
	if _, err := db.Exec(
		`INSERT INTO config_blobs (name, payload, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(name) DO UPDATE SET payload = excluded.payload, updated_at = excluded.updated_at`,
		name, data, now,
	); err != nil {
		return fmt.Errorf("write config blob %s: %w", name, err)
	}

	// Best-effort cleanup of the legacy JSON file once committed in SQLite.
	if legacyPath != "" {
		_ = os.Remove(legacyPath)
	}
	return nil
}

// DeleteRawBlob removes a named config blob from opsbox.db and any legacy file.
func DeleteRawBlob(dir, name string) error {
	db, ok, err := openDBIfExists(dir)
	if err != nil {
		return err
	}
	if ok {
		if _, err := db.Exec(`DELETE FROM config_blobs WHERE name = ?`, name); err != nil {
			return fmt.Errorf("delete config blob %s: %w", name, err)
		}
	}
	if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// BlobExists reports whether a named config blob exists in opsbox.db or as a
// legacy file on disk. Does not create opsbox.db.
func BlobExists(dir, name string) (bool, error) {
	return blobExistsAt(dir, name, filepath.Join(dir, name))
}

func blobExistsAt(dir, name, legacyPath string) (bool, error) {
	if legacyPath != "" {
		if _, err := os.Stat(legacyPath); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	db, ok, err := openDBIfExists(dir)
	if err != nil {
		return false, err
	}
	if ok {
		var exists int
		err := db.QueryRow(`SELECT 1 FROM config_blobs WHERE name = ? LIMIT 1`, name).Scan(&exists)
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
	}
	return false, nil
}

// BlobUpdatedAt returns the last update timestamp for a named config blob,
// matching readConfigBlob's precedence (legacy file on disk first, then opsbox.db).
// Returns os.ErrNotExist when absent.
func BlobUpdatedAt(dir, name string) (time.Time, error) {
	if fi, err := os.Stat(filepath.Join(dir, name)); err == nil {
		return fi.ModTime(), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return time.Time{}, err
	}
	db, ok, err := openDBIfExists(dir)
	if err != nil {
		return time.Time{}, err
	}
	if ok {
		var ts int64
		err := db.QueryRow(`SELECT updated_at FROM config_blobs WHERE name = ?`, name).Scan(&ts)
		if err == nil {
			return time.Unix(0, ts), nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return time.Time{}, err
		}
	}
	return time.Time{}, os.ErrNotExist
}

// LatestBlobModTime returns the most recent update timestamp across names in
// opsbox.db (or legacy files on disk), or zero time if none exist.
func LatestBlobModTime(dir string, names []string) time.Time {
	var latest time.Time
	for _, name := range names {
		ts, err := BlobUpdatedAt(dir, name)
		if err != nil {
			continue
		}
		if ts.After(latest) {
			latest = ts
		}
	}
	return latest
}

// quarantineDBBlob preserves corrupt DB payload bytes on disk as a .corrupt-*
// file and removes the corrupt row from config_blobs.
func quarantineDBBlob(dir, name string, raw []byte) string {
	ts := time.Now().UTC().Format("20060102T150405")
	target := filepath.Join(dir, name+".corrupt-"+ts)
	if err := atomicWriteFile(target, raw, 0600); err != nil {
		return ""
	}
	if db, ok, err := openDBIfExists(dir); err == nil && ok {
		_, _ = db.Exec(`DELETE FROM config_blobs WHERE name = ?`, name)
	}
	return target
}
