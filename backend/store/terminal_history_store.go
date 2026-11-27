package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const terminalHistoryFileName = "terminal-history.json"
const maxHistorySize = 500
const terminalHistoryDebounce = 500 * time.Millisecond

type TerminalHistoryStore struct {
	configDir string

	mu            sync.Mutex
	pending       []HistoryEntry // latest snapshot from the most recent Save call
	timer         *time.Timer
	stop          chan struct{}
	done          chan struct{}
	closed        bool
	closeOnce     sync.Once
	lastSavedHash string // F-105 skip state (pre-persistence content hash)
}

type HistoryEntry struct {
	ID      string `json:"id"`
	Command string `json:"command"`
}

type TerminalHistoryData struct {
	Entries []HistoryEntry `json:"entries"`
}

func NewTerminalHistoryStore(configDir string) *TerminalHistoryStore {
	s := &TerminalHistoryStore{
		configDir: configDir,
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	go s.flushLoop()
	return s
}

func (s *TerminalHistoryStore) filePath() string {
	return filepath.Join(s.configDir, terminalHistoryFileName)
}

// Save records the latest snapshot and arms a 500ms debounce timer. Concurrent
// calls coalesce: only the most recent entries list is written. Use Close or
// Flush to force a synchronous write.
//
// Fixes: F-101.
func (s *TerminalHistoryStore) Save(entries []HistoryEntry) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.pending = entries
	if s.timer == nil {
		s.timer = time.AfterFunc(terminalHistoryDebounce, s.fire)
	} else {
		s.timer.Reset(terminalHistoryDebounce)
	}
	s.mu.Unlock()
	return nil
}

// fire is the timer callback; it triggers a flush.
func (s *TerminalHistoryStore) fire() {
	_ = s.flush(false)
}

// Flush forces an immediate synchronous write of any pending entries. Safe to
// call concurrently with Save; subsequent timer-fired writes within the
// debounce window are coalesced as usual.
func (s *TerminalHistoryStore) Flush() error {
	return s.flush(true)
}

// flush performs the actual write. If sync is true it runs in the caller
// goroutine (used by Flush); otherwise it runs in the timer goroutine (or
// the shutdown goroutine for Close).
func (s *TerminalHistoryStore) flush(sync bool) error {
	s.mu.Lock()
	if sync {
		// Cancel any pending timer so a concurrent fire doesn't double-write.
		if s.timer != nil {
			s.timer.Stop()
		}
	}
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return nil
	}
	entries := s.pending
	s.pending = nil
	last := s.lastSavedHash
	s.mu.Unlock()
	h, err := s.writeAtomic(entries, last)
	s.mu.Lock()
	s.lastSavedHash = h
	s.mu.Unlock()
	return err
}

func normalizeHistoryEntries(entries []HistoryEntry) []HistoryEntry {
	seen := make(map[string]bool)
	result := make([]HistoryEntry, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if entry.Command == "" || seen[entry.Command] {
			continue
		}
		seen[entry.Command] = true
		result = append([]HistoryEntry{entry}, result...)
	}
	if len(result) > maxHistorySize {
		result = result[len(result)-maxHistorySize:]
	}
	return result
}

// writeAtomic dedups and trims, then persists to opsbox.db (terminal_history)
// inside a single transaction while honoring the F-105 content hash-skip.
func (s *TerminalHistoryStore) writeAtomic(entries []HistoryEntry, lastSavedHash string) (string, error) {
	result := normalizeHistoryEntries(entries)
	data := TerminalHistoryData{Entries: result}
	h, err := jsonHash(data)
	if err != nil {
		return lastSavedHash, err
	}
	if h == lastSavedHash {
		return lastSavedHash, nil
	}

	db, err := openDB(s.configDir)
	if err != nil {
		return lastSavedHash, err
	}
	tx, err := db.Begin()
	if err != nil {
		return lastSavedHash, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.Exec(`DELETE FROM terminal_history`); err != nil {
		return lastSavedHash, fmt.Errorf("clear terminal_history: %w", err)
	}
	if len(result) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO terminal_history (id, command, timestamp, connection_id, connection_name, count, seq)
			VALUES (?, ?, ?, '', '', 1, ?)
			ON CONFLICT(id) DO UPDATE SET command = excluded.command, timestamp = excluded.timestamp, seq = excluded.seq`)
		if err != nil {
			return lastSavedHash, err
		}
		now := time.Now().UnixMilli()
		for i, entry := range result {
			id := entry.ID
			if id == "" {
				id = fmt.Sprintf("hist-%d-%d", now, i)
			}
			if _, err := stmt.Exec(id, entry.Command, now, i); err != nil {
				_ = stmt.Close()
				return lastSavedHash, fmt.Errorf("insert terminal_history %s: %w", id, err)
			}
		}
		if err := stmt.Close(); err != nil {
			return lastSavedHash, err
		}
	}
	if err := tx.Commit(); err != nil {
		return lastSavedHash, fmt.Errorf("commit terminal_history: %w", err)
	}
	tx = nil

	// Remove any leftover legacy file once SQLite holds the snapshot.
	_ = os.Remove(s.filePath())
	return h, nil
}

// migrateLegacy moves terminal-history.json into opsbox.db on first access and
// removes the legacy file after commit. Corrupt legacy files are quarantined.
func (s *TerminalHistoryStore) migrateLegacy() error {
	legacyPath := s.filePath()
	raw, err := os.ReadFile(legacyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var data TerminalHistoryData
	if err := json.Unmarshal(raw, &data); err != nil {
		quarantineCorrupt(legacyPath)
		return nil
	}
	normalized := normalizeHistoryEntries(data.Entries)
	if len(normalized) == 0 {
		_ = os.Remove(legacyPath)
		return nil
	}

	// Import legacy entries even when opsbox.db already has older rows so a
	// downgrade-then-upgrade preserves commands recorded on the legacy file.
	if _, err := s.writeAtomic(normalized, forceWrite); err != nil {
		return err
	}
	return nil
}

// flushLoop waits for Close.
func (s *TerminalHistoryStore) flushLoop() {
	defer close(s.done)
	<-s.stop
	s.mu.Lock()
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	// Final synchronous flush before signaling shutdown. Bounded so a hung
	// disk cannot block app shutdown forever.
	done := make(chan struct{})
	go func() { _ = s.flush(false); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		// disk is hung — let the app exit anyway
	}
}

// Close stops the debounce loop. Idempotent and bounded — a hung flushLoop
// (e.g. blocked on disk I/O or a stuck timer callback) cannot block shutdown
// for more than 2 s. Subsequent calls return immediately.
func (s *TerminalHistoryStore) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			close(s.stop)
		}
	})
	select {
	case <-s.done:
	case <-time.After(3 * time.Second):
		// flushLoop never finished — abandon and let the process exit
	}
	return nil
}

func (s *TerminalHistoryStore) Load() ([]HistoryEntry, error) {
	if err := s.migrateLegacy(); err != nil {
		return []HistoryEntry{}, nil
	}
	db, ok, err := openDBIfExists(s.configDir)
	if err != nil || !ok {
		return []HistoryEntry{}, nil
	}

	rows, err := db.Query(`SELECT id, command FROM terminal_history ORDER BY seq ASC`)
	if err != nil {
		return []HistoryEntry{}, nil
	}
	defer rows.Close()

	entries := make([]HistoryEntry, 0)
	for rows.Next() {
		var e HistoryEntry
		if err := rows.Scan(&e.ID, &e.Command); err != nil {
			return []HistoryEntry{}, nil
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return []HistoryEntry{}, nil
	}

	if h, err := jsonHash(TerminalHistoryData{Entries: entries}); err == nil {
		s.mu.Lock()
		s.lastSavedHash = h
		s.mu.Unlock()
	}
	return entries, nil
}

func (s *TerminalHistoryStore) DeleteByIDs(ids []string) error {
	if err := s.Flush(); err != nil {
		return err
	}
	entries, err := s.Load()
	if err != nil {
		return err
	}
	idSet := make(map[string]bool)
	for _, id := range ids {
		idSet[id] = true
	}
	filtered := make([]HistoryEntry, 0, len(entries))
	for _, entry := range entries {
		if !idSet[entry.ID] {
			filtered = append(filtered, entry)
		}
	}
	s.mu.Lock()
	last := s.lastSavedHash
	s.mu.Unlock()
	h, err := s.writeAtomic(filtered, last)
	s.mu.Lock()
	s.lastSavedHash = h
	if err == nil {
		s.pending = nil
		if s.timer != nil {
			s.timer.Stop()
		}
	}
	s.mu.Unlock()
	return err
}

// Search queries terminal_history via FTS5 (falling back to substring LIKE for
// punctuation-heavy shell commands such as pipelines or operators).
func (s *TerminalHistoryStore) Search(query string, limit int) ([]HistoryEntry, error) {
	if err := s.Flush(); err != nil {
		return nil, err
	}
	if err := s.migrateLegacy(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	db, ok, err := openDBIfExists(s.configDir)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []HistoryEntry{}, nil
	}

	q := strings.TrimSpace(query)
	if q == "" {
		return s.scanHistoryRows(db.Query(`SELECT id, command FROM terminal_history ORDER BY seq DESC LIMIT ?`, limit))
	}

	if ftsQuery := buildFTS5Query(q); ftsQuery != "" {
		entries, err := s.scanHistoryRows(db.Query(
			`SELECT h.id, h.command
			 FROM terminal_history_fts f
			 JOIN terminal_history h ON h.rowid = f.rowid
			 WHERE terminal_history_fts MATCH ?
			 ORDER BY bm25(terminal_history_fts), h.seq DESC
			 LIMIT ?`,
			ftsQuery, limit,
		))
		if err == nil && len(entries) > 0 {
			return entries, nil
		}
	}

	likePattern := "%" + escapeLike(q) + "%"
	return s.scanHistoryRows(db.Query(
		`SELECT id, command FROM terminal_history WHERE command LIKE ? ESCAPE '\' ORDER BY seq DESC LIMIT ?`,
		likePattern, limit,
	))
}

func (s *TerminalHistoryStore) scanHistoryRows(rows *sql.Rows, err error) ([]HistoryEntry, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	entries := make([]HistoryEntry, 0)
	for rows.Next() {
		var e HistoryEntry
		if err := rows.Scan(&e.ID, &e.Command); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func buildFTS5Query(q string) string {
	fields := strings.Fields(q)
	if len(fields) == 0 {
		return ""
	}
	terms := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.ReplaceAll(f, `"`, `""`)
		if cleaned == "" {
			continue
		}
		terms = append(terms, `"`+cleaned+`"*`)
	}
	return strings.Join(terms, " ")
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
