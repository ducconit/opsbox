package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	aiSessionFileName = "ai-sessions.json"
	aiSessionDirName  = "ai-sessions"
)

type AISessionData struct {
	Sessions         []AISessionEntry `json:"sessions"`
	CurrentSessionID string           `json:"currentSessionId"`
}

type AISessionEntry struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	CreatedAt      int64             `json:"createdAt"`
	UpdatedAt      int64             `json:"updatedAt"`
	Messages       []AIMessageEntry  `json:"messages"`
	ContextSummary *AIContextSummary `json:"contextSummary,omitempty"`
}

// AIContextSummary is a checkpoint for API context only. Messages remain intact.
type AIContextSummary struct {
	Version          int    `json:"version"`
	Content          string `json:"content"`
	ThroughMessageID string `json:"throughMessageId"`
	CreatedAt        int64  `json:"createdAt"`
}

type AIMessageEntry struct {
	ID            string        `json:"id"`
	Role          string        `json:"role"`
	Content       string        `json:"content"`
	Thinking      string        `json:"thinking,omitempty"`
	CreatedAt     int64         `json:"createdAt,omitempty"`
	ThinkingDurMs int64         `json:"thinkingDurationMs,omitempty"`
	ToolCallID    string        `json:"tool_call_id,omitempty"`
	ToolCalls     []interface{} `json:"tool_calls,omitempty"`
	PendingTools  []interface{} `json:"pendingTools,omitempty"`
	RawAPIMsg     string        `json:"_rawApiMsg,omitempty"`
	ContextHeader string        `json:"_contextHeader,omitempty"`
	// Attachments carries the user message's image / text-file attachments
	// (see frontend AIAttachment). Omitted entirely for the overwhelming
	// majority of messages, and absent from sessions written before the
	// feature existed — decoding simply leaves it nil, so old files load
	// unchanged.
	Attachments []interface{} `json:"attachments,omitempty"`
}

type AISessionStore struct {
	configDir string

	mu sync.Mutex
	// shardHashes caches each session's content hash (id → jsonHash)
	// so Save only updates rows whose content actually changed.
	shardHashes map[string]string
}

func NewAISessionStore(configDir string) (*AISessionStore, error) {
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return nil, err
	}
	return &AISessionStore{configDir: configDir}, nil
}

func (s *AISessionStore) filePath() string {
	return filepath.Join(s.configDir, aiSessionFileName)
}

func (s *AISessionStore) shardDir() string {
	return filepath.Join(s.configDir, aiSessionDirName)
}

// Save persists each session into the ai_sessions SQLite table inside a single
// transaction, updating only changed payloads (F-103/F-105) and removing any
// orphan sessions no longer present in data.Sessions.
func (s *AISessionStore) Save(data AISessionData) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.migrateLegacyLocked(); err != nil {
		return err
	}

	db, err := openDB(s.configDir)
	if err != nil {
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	wanted := make(map[string]struct{}, len(data.Sessions))
	nextHashes := make(map[string]string, len(data.Sessions))

	for seq, sess := range data.Sessions {
		if sess.ID == "" {
			continue
		}
		wanted[sess.ID] = struct{}{}

		payload, err := json.MarshalIndent(sess, "", "  ")
		if err != nil {
			return fmt.Errorf("marshal session %s: %w", sess.ID, err)
		}
		h, err := jsonHash(sess)
		if err != nil {
			return fmt.Errorf("hash session %s: %w", sess.ID, err)
		}
		nextHashes[sess.ID] = h

		if s.shardHashes[sess.ID] == h {
			// Keep sequence order up-to-date even when payload didn't change.
			if _, err := tx.Exec(`UPDATE ai_sessions SET seq = ? WHERE id = ? AND seq != ?`, seq, sess.ID, seq); err != nil {
				return fmt.Errorf("update session order %s: %w", sess.ID, err)
			}
			continue
		}

		if _, err := tx.Exec(
			`INSERT INTO ai_sessions (id, name, created_at, updated_at, seq, payload, content_hash)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET
			   name = excluded.name,
			   created_at = excluded.created_at,
			   updated_at = excluded.updated_at,
			   seq = excluded.seq,
			   payload = excluded.payload,
			   content_hash = excluded.content_hash`,
			sess.ID, sess.Name, sess.CreatedAt, sess.UpdatedAt, seq, payload, h,
		); err != nil {
			return fmt.Errorf("upsert session %s: %w", sess.ID, err)
		}
	}

	// Remove orphan rows no longer present in data.Sessions.
	rows, err := tx.Query(`SELECT id FROM ai_sessions`)
	if err != nil {
		return err
	}
	var orphans []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		if _, keep := wanted[id]; !keep {
			orphans = append(orphans, id)
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range orphans {
		if _, err := tx.Exec(`DELETE FROM ai_sessions WHERE id = ?`, id); err != nil {
			return fmt.Errorf("delete orphan session %s: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	tx = nil

	s.shardHashes = nextHashes
	return nil
}

// Load reads every session from opsbox.db (ai_sessions), running any one-time
// migration from legacy ai-sessions.json and ai-sessions/*.json shards first.
func (s *AISessionStore) Load() (AISessionData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.migrateLegacyLocked(); err != nil {
		// Migration failures must not block load — fall through to DB scan.
		_ = err
	}

	out := AISessionData{Sessions: []AISessionEntry{}, CurrentSessionID: ""}

	db, ok, err := openDBIfExists(s.configDir)
	if err != nil {
		return AISessionData{}, err
	}
	if !ok {
		return out, nil
	}

	rows, err := db.Query(`SELECT id, payload, content_hash FROM ai_sessions ORDER BY seq ASC, updated_at DESC, id ASC`)
	if err != nil {
		return AISessionData{}, err
	}
	defer rows.Close()

	hashes := make(map[string]string)
	var corruptIDs []string
	var corruptPayloads [][]byte
	for rows.Next() {
		var id, hash string
		var payload []byte
		if err := rows.Scan(&id, &payload, &hash); err != nil {
			return AISessionData{}, err
		}
		var sess AISessionEntry
		if err := json.Unmarshal(payload, &sess); err != nil || sess.ID == "" {
			corruptIDs = append(corruptIDs, id)
			corruptPayloads = append(corruptPayloads, payload)
			continue
		}
		if hash == "" {
			if h, err := jsonHash(sess); err == nil {
				hash = h
			}
		}
		hashes[sess.ID] = hash
		out.Sessions = append(out.Sessions, sess)
	}
	if err := rows.Err(); err != nil {
		return AISessionData{}, err
	}
	_ = rows.Close()

	for i, id := range corruptIDs {
		quarantineDBBlob(s.configDir, aiSessionDirName+"-"+filepath.Base(id)+".json", corruptPayloads[i])
		_, _ = db.Exec(`DELETE FROM ai_sessions WHERE id = ?`, id)
	}

	s.shardHashes = hashes
	return out, nil
}

// migrateLegacyLocked imports both the legacy monolithic ai-sessions.json file
// and legacy ai-sessions/*.json shard files into opsbox.db, deleting migrated
// files only after SQLite commit succeeds. Caller must hold s.mu.
func (s *AISessionStore) migrateLegacyLocked() error {
	if err := s.migrateLegacyMonolithicLocked(); err != nil {
		return err
	}
	return s.migrateLegacyShardsLocked()
}

func (s *AISessionStore) migrateLegacyMonolithicLocked() error {
	legacyPath := s.filePath()
	raw, err := os.ReadFile(legacyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var legacy AISessionData
	if err := json.Unmarshal(raw, &legacy); err != nil {
		quarantineCorrupt(legacyPath)
		return nil
	}
	if len(legacy.Sessions) > 0 {
		if err := s.upsertMigratedSessionsLocked(legacy.Sessions); err != nil {
			return err
		}
	}
	return os.Remove(legacyPath)
}

func (s *AISessionStore) migrateLegacyShardsLocked() error {
	entries, err := os.ReadDir(s.shardDir())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}

	var migratedSessions []AISessionEntry
	var migratedPaths []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(s.shardDir(), e.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var sess AISessionEntry
		if err := json.Unmarshal(raw, &sess); err != nil {
			quarantineCorrupt(path)
			continue
		}
		if sess.ID == "" {
			_ = os.Remove(path)
			continue
		}
		migratedSessions = append(migratedSessions, sess)
		migratedPaths = append(migratedPaths, path)
	}

	if len(migratedSessions) > 0 {
		if err := s.upsertMigratedSessionsLocked(migratedSessions); err != nil {
			return err
		}
	}
	for _, p := range migratedPaths {
		_ = os.Remove(p)
	}
	// Remove empty shard directory; leaves directory intact if .corrupt-* remain.
	_ = os.Remove(s.shardDir())
	return nil
}

func (s *AISessionStore) upsertMigratedSessionsLocked(sessions []AISessionEntry) error {
	db, err := openDB(s.configDir)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	var maxSeq sql.NullInt64
	_ = tx.QueryRow(`SELECT MAX(seq) FROM ai_sessions`).Scan(&maxSeq)
	baseSeq := 0
	if maxSeq.Valid {
		baseSeq = int(maxSeq.Int64) + 1
	}

	if s.shardHashes == nil {
		s.shardHashes = make(map[string]string)
	}

	for i, sess := range sessions {
		if sess.ID == "" {
			continue
		}
		payload, err := json.MarshalIndent(sess, "", "  ")
		if err != nil {
			return err
		}
		h, err := jsonHash(sess)
		if err != nil {
			return err
		}
		seq := baseSeq + i
		if _, err := tx.Exec(
			`INSERT INTO ai_sessions (id, name, created_at, updated_at, seq, payload, content_hash)
			 VALUES (?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(id) DO UPDATE SET
			   name = excluded.name,
			   created_at = excluded.created_at,
			   updated_at = excluded.updated_at,
			   payload = excluded.payload,
			   content_hash = excluded.content_hash`,
			sess.ID, sess.Name, sess.CreatedAt, sess.UpdatedAt, seq, payload, h,
		); err != nil {
			return err
		}
		s.shardHashes[sess.ID] = h
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	tx = nil
	return nil
}
