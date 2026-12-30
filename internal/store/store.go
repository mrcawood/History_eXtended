package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

type dbtx interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

type Store struct {
	db *sql.DB
	q  dbtx
}

func New(db *sql.DB) *Store {
	return &Store{db: db, q: db}
}

// WithTx returns a Store bound to tx for transactional batches.
func (s *Store) WithTx(tx *sql.Tx) *Store {
	return &Store{db: s.db, q: tx}
}

// Begin starts a transaction on the underlying DB.
func (s *Store) Begin() (*sql.Tx, error) {
	return s.db.Begin()
}

// PreEvent from spool (t=pre)
type PreEvent struct {
	T    string  `json:"t"`
	Ts   float64 `json:"ts"`
	Sid  string  `json:"sid"`
	Seq  int     `json:"seq"`
	Cmd  string  `json:"cmd"`
	Cwd  string  `json:"cwd"`
	Tty  string  `json:"tty"`
	Host string  `json:"host"`
}

// PostEvent from spool (t=post)
type PostEvent struct {
	T     string  `json:"t"`
	Ts    float64 `json:"ts"`
	Sid   string  `json:"sid"`
	Seq   int     `json:"seq"`
	Exit  int     `json:"exit"`
	DurMs int64   `json:"dur_ms"`
	Pipe  []int   `json:"pipe"`
}

// CmdID returns cmd_id for cmd_text, inserting into command_dict if new.
func (s *Store) CmdID(cmdText string, ts float64) (int64, error) {
	trimmed := strings.TrimSpace(cmdText)
	hash := sha256.Sum256([]byte(trimmed))
	hashHex := hex.EncodeToString(hash[:])
	now := ts
	if now == 0 {
		now = float64(time.Now().UnixNano()) / 1e9
	}
	_, err := s.q.Exec(
		`INSERT OR IGNORE INTO command_dict (cmd_hash, cmd_text, first_seen_at) VALUES (?, ?, ?)`,
		hashHex, trimmed, now,
	)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.q.QueryRow(`SELECT cmd_id FROM command_dict WHERE cmd_hash = ?`, hashHex).Scan(&id)
	return id, err
}

// EnsureSession creates or updates session. Returns nil if session exists.
func (s *Store) EnsureSession(sessionID, host, tty, initialCwd string, startedAt float64) error {
	_, err := s.q.Exec(
		`INSERT OR IGNORE INTO sessions (session_id, started_at, host, tty, shell, initial_cwd) VALUES (?, ?, ?, ?, 'zsh', ?)`,
		sessionID, startedAt, host, tty, initialCwd,
	)
	return err
}

// UpdateSessionEnded updates ended_at for session, skipping no-op writes.
func (s *Store) UpdateSessionEnded(sessionID string, endedAt float64) error {
	_, err := s.q.Exec(
		`UPDATE sessions SET ended_at = ? WHERE session_id = ? AND (ended_at IS NULL OR ended_at != ?)`,
		endedAt, sessionID, endedAt,
	)
	return err
}

// PinSession sets pinned=1 for the session (M6). Exempts from retention.
func (s *Store) PinSession(sessionID string) error {
	res, err := s.q.Exec(`UPDATE sessions SET pinned = 1 WHERE session_id = ?`, sessionID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// LastSessionID returns the session ID of the most recent event.
func (s *Store) LastSessionID() (string, error) {
	var sid string
	err := s.q.QueryRow(`SELECT session_id FROM events ORDER BY COALESCE(ended_at, started_at) DESC LIMIT 1`).Scan(&sid)
	if err != nil {
		return "", err
	}
	return sid, nil
}

// EnsureImportSession creates an import session. host may be empty.
func (s *Store) EnsureImportSession(sessionID, batchID, sourceFile, host string, startedAt float64) error {
	if host == "" {
		host = "import"
	}
	_, err := s.q.Exec(
		`INSERT OR IGNORE INTO sessions (session_id, started_at, host, origin, import_batch_id, source_file) VALUES (?, ?, ?, 'import', ?, ?)`,
		sessionID, startedAt, host, batchID, sourceFile,
	)
	return err
}

// InsertImportEvent inserts an import event with provenance. Populates events_fts.
// qualityTier: "high", "medium", or "low". durationMs may be 0 for unknown.
func (s *Store) InsertImportEvent(cmd string, startedAt float64, durationMs int64, seq int, sessionID string, cmdID int64, qualityTier, sourceFile, sourceHost, batchID string) (bool, error) {
	endedAt := startedAt
	if durationMs > 0 {
		endedAt = startedAt + float64(durationMs)/1000
	}
	res, err := s.q.Exec(
		`INSERT OR IGNORE INTO events (session_id, seq, started_at, ended_at, duration_ms, exit_code, pipe_status_json, cwd, cmd_id, origin, quality_tier, source_file, source_host, import_batch_id) VALUES (?, ?, ?, ?, ?, NULL, '[]', '', ?, 'import', ?, ?, ?, ?)`,
		sessionID, seq, startedAt, endedAt, durationMs, cmdID, qualityTier, sourceFile, sourceHost, batchID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		eventID, _ := res.LastInsertId()
		_, _ = s.q.Exec(`INSERT INTO events_fts(rowid, cmd_text, cwd) VALUES (?, ?, ?)`, eventID, cmd, "")
	}
	return n > 0, nil
}

// SyncSessionID returns the composite session_id for sync: node_id|orig_session_id.
func SyncSessionID(nodeID, origSessionID string) string {
	return nodeID + "|" + origSessionID
}

// InsertSyncEvent inserts an event from sync. Uses INSERT OR IGNORE for idempotency.
// sessionIDInDB must be SyncSessionID(nodeID, origSessionID).
func (s *Store) InsertSyncEvent(cmd string, startedAt, endedAt float64, durationMs int64, exitCode *int, seq int, sessionIDInDB, cwd string, cmdID int64) (bool, error) {
	var exit interface{} = nil
	if exitCode != nil {
		exit = *exitCode
	}
	res, err := s.q.Exec(
		`INSERT OR IGNORE INTO events (session_id, seq, started_at, ended_at, duration_ms, exit_code, pipe_status_json, cwd, cmd_id, origin) VALUES (?, ?, ?, ?, ?, ?, '[]', ?, ?, 'sync')`,
		sessionIDInDB, seq, startedAt, endedAt, durationMs, exit, cwd, cmdID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		eventID, _ := res.LastInsertId()
		_, _ = s.q.Exec(`INSERT INTO events_fts(rowid, cmd_text, cwd) VALUES (?, ?, ?)`, eventID, cmd, cwd)
	}
	return n > 0, nil
}

// EnsureSyncSession creates a session for sync import. host may include node label.
func (s *Store) EnsureSyncSession(sessionIDInDB, host, tty, initialCwd string, startedAt float64) error {
	_, err := s.q.Exec(
		`INSERT OR IGNORE INTO sessions (session_id, started_at, host, tty, shell, initial_cwd, origin) VALUES (?, ?, ?, ?, 'zsh', ?, 'sync')`,
		sessionIDInDB, startedAt, host, tty, initialCwd,
	)
	return err
}

// InsertEvent inserts an event. Uses INSERT OR IGNORE for idempotency.
// Returns true if a row was inserted, false if ignored (duplicate).
// When inserted, also populates events_fts for FTS search.
func (s *Store) InsertEvent(pre *PreEvent, post *PostEvent, cmdID int64) (bool, error) {
	pipeJSON := "[]"
	if len(post.Pipe) > 0 {
		b, _ := json.Marshal(post.Pipe)
		pipeJSON = string(b)
	}
	res, err := s.q.Exec(
		`INSERT OR IGNORE INTO events (session_id, seq, started_at, ended_at, duration_ms, exit_code, pipe_status_json, cwd, cmd_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		pre.Sid, pre.Seq, pre.Ts, post.Ts, post.DurMs, post.Exit, pipeJSON, pre.Cwd, cmdID,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		eventID, _ := res.LastInsertId()
		_, _ = s.q.Exec(
			`INSERT INTO events_fts(rowid, cmd_text, cwd) VALUES (?, ?, ?)`,
			eventID, pre.Cmd, pre.Cwd,
		)
	}
	return n > 0, nil
}
