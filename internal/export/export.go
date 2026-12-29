package export

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/mrcawood/History_eXtended/internal/artifact"
)

// JSONLSchemaVersion is the schema_version emitted in each JSONL record.
const JSONLSchemaVersion = "1.0.0"

// SessionExport holds session + events + artifacts for export.
type SessionExport struct {
	SessionID string
	Host      string
	StartedAt float64
	EndedAt   *float64
	Events    []EventExport
	Artifacts []ArtifactRef
}

// EventExport is an event for export.
type EventExport struct {
	EventID    int64
	Seq        int
	StartedAt  float64
	EndedAt    *float64
	DurationMs *int64
	ExitCode   int
	// ExitCodeNull records that SQLite stored a NULL exit_code. Markdown
	// keeps rendering NULL as exit=0 for compatibility; JSONL emits null.
	ExitCodeNull bool
	Cwd          string
	Cmd          string
}

// ArtifactRef is an attached artifact reference.
type ArtifactRef struct {
	ArtifactID int64
	Kind       string
	BlobPath   string
}

// Redact applies Skeletonize to text when redact is true.
func Redact(text string, redact bool) string {
	if !redact {
		return text
	}
	return artifact.Skeletonize(text)
}

// ExportSession loads session export data (read-only).
func ExportSession(conn *sql.DB, sessionID string) (*SessionExport, error) {
	var host string
	var startedAt float64
	var endedAt sql.NullFloat64
	err := conn.QueryRow(`SELECT host, started_at, ended_at FROM sessions WHERE session_id = ?`, sessionID).
		Scan(&host, &startedAt, &endedAt)
	if err != nil {
		return nil, err
	}

	// Select the newest 10000 events (matching the base GetSessionEvents
	// ORDER BY seq DESC LIMIT 10000 semantics) and emit them in ascending order.
	rows, err := conn.Query(`
		SELECT e.event_id, e.seq, e.started_at, e.ended_at, e.duration_ms, e.exit_code,
		       COALESCE(e.cwd, ''), COALESCE(c.cmd_text, '')
		FROM events e
		LEFT JOIN command_dict c ON e.cmd_id = c.cmd_id
		WHERE e.session_id = ?
		ORDER BY e.seq DESC, e.event_id DESC
		LIMIT 10000
	`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	evExports := make([]EventExport, 0)
	for rows.Next() {
		var e EventExport
		var evEnded sql.NullFloat64
		var durMs sql.NullInt64
		var exitCode sql.NullInt64
		if err := rows.Scan(&e.EventID, &e.Seq, &e.StartedAt, &evEnded, &durMs, &exitCode, &e.Cwd, &e.Cmd); err != nil {
			return nil, fmt.Errorf("scan event row: %w", err)
		}
		if evEnded.Valid {
			v := evEnded.Float64
			e.EndedAt = &v
		}
		if durMs.Valid {
			v := durMs.Int64
			e.DurationMs = &v
		}
		if exitCode.Valid {
			e.ExitCode = int(exitCode.Int64)
		} else {
			e.ExitCodeNull = true
		}
		evExports = append(evExports, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	sort.SliceStable(evExports, func(i, j int) bool {
		if evExports[i].Seq != evExports[j].Seq {
			return evExports[i].Seq < evExports[j].Seq
		}
		return evExports[i].EventID < evExports[j].EventID
	})

	arows, err := conn.Query(`SELECT artifact_id, COALESCE(kind, ''), COALESCE(blob_path, '') FROM artifacts WHERE linked_session_id = ? ORDER BY artifact_id ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = arows.Close() }()
	artifacts := make([]ArtifactRef, 0)
	for arows.Next() {
		var a ArtifactRef
		if err := arows.Scan(&a.ArtifactID, &a.Kind, &a.BlobPath); err != nil {
			return nil, fmt.Errorf("scan artifact row: %w", err)
		}
		artifacts = append(artifacts, a)
	}
	if err := arows.Err(); err != nil {
		return nil, err
	}

	se := &SessionExport{
		SessionID: sessionID,
		Host:      host,
		StartedAt: startedAt,
		Events:    evExports,
		Artifacts: artifacts,
	}
	if endedAt.Valid {
		v := endedAt.Float64
		se.EndedAt = &v
	}
	return se, nil
}

// ExportAllSessions loads every session row ordered deterministically by
// started_at, then session_id. Sessions with no events are included.
func ExportAllSessions(conn *sql.DB) ([]*SessionExport, error) {
	rows, err := conn.Query(`SELECT session_id FROM sessions ORDER BY started_at ASC, session_id ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var sessionIDs []string
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			return nil, fmt.Errorf("scan session row: %w", err)
		}
		sessionIDs = append(sessionIDs, sid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close()

	out := make([]*SessionExport, 0, len(sessionIDs))
	for _, sid := range sessionIDs {
		exp, err := ExportSession(conn, sid)
		if err != nil {
			return nil, err
		}
		out = append(out, exp)
	}
	return out, nil
}

// jsonlSession is the deterministic JSONL record shape for one session.
type jsonlSession struct {
	SchemaVersion string          `json:"schema_version"`
	SessionID     string          `json:"session_id"`
	Host          string          `json:"host"`
	StartedAt     float64         `json:"started_at"`
	EndedAt       *float64        `json:"ended_at"`
	Events        []jsonlEvent    `json:"events"`
	Artifacts     []jsonlArtifact `json:"artifacts"`
}

// jsonlEvent is the deterministic JSONL shape for one event.
type jsonlEvent struct {
	EventID    int64    `json:"event_id"`
	Seq        int      `json:"seq"`
	StartedAt  float64  `json:"started_at"`
	EndedAt    *float64 `json:"ended_at"`
	DurationMs *int64   `json:"duration_ms"`
	ExitCode   *int     `json:"exit_code"`
	Cwd        string   `json:"cwd"`
	Cmd        string   `json:"cmd"`
}

// jsonlArtifact is the deterministic JSONL shape for one artifact reference.
type jsonlArtifact struct {
	ArtifactID int64  `json:"artifact_id"`
	Kind       string `json:"kind"`
	BlobPath   string `json:"blob_path"`
}

func encodeJSONLSession(exp *SessionExport, redact bool) ([]byte, error) {
	if exp == nil {
		return nil, fmt.Errorf("cannot encode nil session")
	}
	events := make([]EventExport, len(exp.Events))
	copy(events, exp.Events)
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].Seq != events[j].Seq {
			return events[i].Seq < events[j].Seq
		}
		return events[i].EventID < events[j].EventID
	})

	rec := jsonlSession{
		SchemaVersion: JSONLSchemaVersion,
		SessionID:     exp.SessionID,
		Host:          exp.Host,
		StartedAt:     exp.StartedAt,
		EndedAt:       exp.EndedAt,
		Events:        make([]jsonlEvent, 0, len(events)),
		Artifacts:     make([]jsonlArtifact, 0, len(exp.Artifacts)),
	}
	for _, e := range events {
		var exitCode *int
		if !e.ExitCodeNull {
			v := e.ExitCode
			exitCode = &v
		}
		rec.Events = append(rec.Events, jsonlEvent{
			EventID:    e.EventID,
			Seq:        e.Seq,
			StartedAt:  e.StartedAt,
			EndedAt:    e.EndedAt,
			DurationMs: e.DurationMs,
			ExitCode:   exitCode,
			Cwd:        Redact(e.Cwd, redact),
			Cmd:        Redact(e.Cmd, redact),
		})
	}
	for _, a := range exp.Artifacts {
		rec.Artifacts = append(rec.Artifacts, jsonlArtifact{
			ArtifactID: a.ArtifactID,
			Kind:       a.Kind,
			BlobPath:   a.BlobPath,
		})
	}
	return json.Marshal(rec)
}

// JSONL formats one session as a single compact JSON object line terminated
// by a newline. Encoding errors are returned with no partial line.
func JSONL(exp *SessionExport, redact bool) (string, error) {
	line, err := encodeJSONLSession(exp, redact)
	if err != nil {
		return "", err
	}
	return string(line) + "\n", nil
}

// JSONLAll formats multiple sessions as JSONL, ordered deterministically by
// started_at then session_id, one line per session. Nil entries are skipped.
// Encoding errors return an empty string and the error (no partial output).
func JSONLAll(exps []*SessionExport, redact bool) (string, error) {
	ordered := make([]*SessionExport, 0, len(exps))
	for _, exp := range exps {
		if exp != nil {
			ordered = append(ordered, exp)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].StartedAt != ordered[j].StartedAt {
			return ordered[i].StartedAt < ordered[j].StartedAt
		}
		return ordered[i].SessionID < ordered[j].SessionID
	})
	var b strings.Builder
	for _, exp := range ordered {
		line, err := JSONL(exp, redact)
		if err != nil {
			return "", err
		}
		b.WriteString(line)
	}
	return b.String(), nil
}

// Markdown formats the export as markdown.
func Markdown(exp *SessionExport, redact bool) string {
	var b strings.Builder
	b.WriteString("# Session Export\n\n")
	b.WriteString(fmt.Sprintf("- **Session:** %s\n", exp.SessionID))
	b.WriteString(fmt.Sprintf("- **Host:** %s\n", exp.Host))
	b.WriteString(fmt.Sprintf("- **Started:** %.0f\n\n", exp.StartedAt))
	b.WriteString("## Events\n\n")
	for _, e := range exp.Events {
		cmd := Redact(e.Cmd, redact)
		cwd := Redact(e.Cwd, redact)
		// Preserve existing Markdown rendering: NULL exit_code displays as 0.
		b.WriteString(fmt.Sprintf("- [%d] exit=%d  %s\n", e.Seq, e.ExitCode, cmd))
		if cwd != "" {
			b.WriteString(fmt.Sprintf("  cwd: %s\n", cwd))
		}
	}
	if len(exp.Artifacts) > 0 {
		b.WriteString("\n## Attached Artifacts\n\n")
		for _, a := range exp.Artifacts {
			b.WriteString(fmt.Sprintf("- %s (artifact %d): %s\n", a.Kind, a.ArtifactID, a.BlobPath))
		}
	}
	return b.String()
}
