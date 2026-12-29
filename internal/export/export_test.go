package export

import (
	"database/sql"
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrcawood/History_eXtended/internal/artifact"
	"github.com/mrcawood/History_eXtended/internal/db"
	"github.com/mrcawood/History_eXtended/internal/store"
)

func floatPtr(v float64) *float64 { return &v }
func int64Ptr(v int64) *int64     { return &v }

func TestRedact(t *testing.T) {
	tests := []struct {
		text   string
		redact bool
		want   string
	}{
		{"make test", false, "make test"},
		{"make test", true, "make test"},
		{"run at 1707734400.123", true, "run at <TS>"},
		{"error at 0x7f8b2c3d4e5f", true, "error at <ADDR>"},
		{"pid 12345 failed", true, "pid <ID> failed"},
	}
	for _, tt := range tests {
		got := Redact(tt.text, tt.redact)
		if got != tt.want {
			t.Errorf("Redact(%q, %v) = %q, want %q", tt.text, tt.redact, got, tt.want)
		}
	}
}

func TestMarkdown(t *testing.T) {
	t.Run("basic", func(t *testing.T) {
		exp := &SessionExport{
			SessionID: "s1",
			Host:      "myhost",
			StartedAt: 1707734400,
			Events: []EventExport{
				{Seq: 1, ExitCode: 0, Cwd: "/home/u", Cmd: "make test"},
				{Seq: 2, ExitCode: 1, Cwd: "/home/u", Cmd: "pwd"},
			},
		}
		out := Markdown(exp, false)
		if !strings.Contains(out, "# Session Export") {
			t.Errorf("missing header: %s", out)
		}
		if !strings.Contains(out, "s1") || !strings.Contains(out, "Session") {
			t.Errorf("missing session: %s", out)
		}
		if !strings.Contains(out, "[1] exit=0  make test") {
			t.Errorf("missing event 1: %s", out)
		}
		if !strings.Contains(out, "[2] exit=1  pwd") {
			t.Errorf("missing event 2: %s", out)
		}
		if !strings.Contains(out, "cwd: /home/u") {
			t.Errorf("missing cwd: %s", out)
		}
	})

	t.Run("empty events", func(t *testing.T) {
		exp := &SessionExport{
			SessionID: "s2",
			Host:      "host",
			StartedAt: 1707734400,
			Events:    nil,
		}
		out := Markdown(exp, false)
		if !strings.Contains(out, "## Events") {
			t.Errorf("missing events section: %s", out)
		}
	})

	t.Run("redacted", func(t *testing.T) {
		exp := &SessionExport{
			SessionID: "s3",
			Host:      "host",
			StartedAt: 1707734400,
			Events: []EventExport{
				{Seq: 1, ExitCode: 0, Cwd: "/home/u", Cmd: "log at 1707734400.123"},
			},
		}
		out := Markdown(exp, true)
		if !strings.Contains(out, "log at <TS>") {
			t.Errorf("expected skeletonized cmd: %s", out)
		}
		// cwd should pass through Redact; empty or unchanged for "/home/u"
		if strings.Contains(out, "1707734400") && !strings.Contains(out, "log at <TS>") {
			t.Errorf("cmd should be redacted: %s", out)
		}
	})

	t.Run("with artifacts", func(t *testing.T) {
		exp := &SessionExport{
			SessionID: "s4",
			Host:      "host",
			StartedAt: 1707734400,
			Events:    []EventExport{{Seq: 1, ExitCode: 0, Cwd: "", Cmd: "echo hi"}},
			Artifacts: []ArtifactRef{
				{ArtifactID: 42, Kind: "log", BlobPath: "/path/to/blob.zst"},
			},
		}
		out := Markdown(exp, false)
		if !strings.Contains(out, "## Attached Artifacts") {
			t.Errorf("missing artifacts section: %s", out)
		}
		if !strings.Contains(out, "log (artifact 42):") {
			t.Errorf("missing artifact ref: %s", out)
		}
	})
}

func TestExportSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	st := store.New(conn)
	sessionID := "export-session"
	st.EnsureSession(sessionID, "testhost", "pts/0", "/home/u", 1707734400)
	cmdID, _ := st.CmdID("make test", 1707734400)
	st.InsertEvent(
		&store.PreEvent{Sid: sessionID, Seq: 1, Ts: 1707734400, Cmd: "make test", Cwd: "/home/u", Tty: "pts/0", Host: "testhost"},
		&store.PostEvent{Sid: sessionID, Seq: 1, Ts: 1707734401, Exit: 0, DurMs: 1000, Pipe: []int{}},
		cmdID,
	)
	cmdID2, _ := st.CmdID("pwd", 1707734401)
	st.InsertEvent(
		&store.PreEvent{Sid: sessionID, Seq: 2, Ts: 1707734401, Cmd: "pwd", Cwd: "/home/u", Tty: "pts/0", Host: "testhost"},
		&store.PostEvent{Sid: sessionID, Seq: 2, Ts: 1707734402, Exit: 1, DurMs: 100, Pipe: []int{}},
		cmdID2,
	)

	// Insert artifact
	sha := "a1b2c3d4e5f6789012345678901234567890abcdef1234567890abcdef12345678"
	conn.Exec(`INSERT INTO blobs (sha256, storage_path, byte_len, compression, created_at) VALUES (?, ?, 1, 'zstd', ?)`,
		sha, "/blobs/ab/"+sha+".zst", 1707734400.0)
	conn.Exec(`INSERT INTO artifacts (created_at, kind, sha256, byte_len, blob_path, skeleton_hash, linked_session_id) VALUES (?, 'log', ?, 1, ?, ?, ?)`,
		1707734400.0, sha, "/blobs/ab/"+sha+".zst", artifact.SkeletonHash("x"), sessionID)

	exp, err := ExportSession(conn, sessionID)
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if exp.SessionID != sessionID {
		t.Errorf("SessionID = %q, want %q", exp.SessionID, sessionID)
	}
	if exp.Host != "testhost" {
		t.Errorf("Host = %q, want testhost", exp.Host)
	}
	if len(exp.Events) != 2 {
		t.Fatalf("Events count = %d, want 2", len(exp.Events))
	}
	if exp.Events[0].Seq != 1 || exp.Events[0].Cmd != "make test" || exp.Events[0].ExitCode != 0 {
		t.Errorf("Events[0] = %+v", exp.Events[0])
	}
	if exp.Events[1].Seq != 2 || exp.Events[1].Cmd != "pwd" || exp.Events[1].ExitCode != 1 {
		t.Errorf("Events[1] = %+v", exp.Events[1])
	}
	if len(exp.Artifacts) != 1 {
		t.Fatalf("Artifacts count = %d, want 1", len(exp.Artifacts))
	}
	if exp.Artifacts[0].Kind != "log" {
		t.Errorf("Artifact Kind = %q, want log", exp.Artifacts[0].Kind)
	}
}

func TestExportSession_NotFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	_, err = ExportSession(conn, "nonexistent-session")
	if err == nil {
		t.Error("ExportSession: want error for missing session")
	}
}

func TestJSONLBasicShape(t *testing.T) {
	exp := &SessionExport{
		SessionID: "sess-1",
		Host:      "myhost",
		StartedAt: 1707734400,
		EndedAt:   floatPtr(1707734410),
		// Deliberately out of seq order; formatter must sort by seq.
		Events: []EventExport{
			{EventID: 22, Seq: 2, StartedAt: 1707734401, EndedAt: floatPtr(1707734402), DurationMs: int64Ptr(1200), ExitCode: 1, Cwd: "/home/u", Cmd: "pwd"},
			{EventID: 21, Seq: 1, StartedAt: 1707734400.5, EndedAt: nil, DurationMs: nil, ExitCode: 0, Cwd: "/home/u", Cmd: "make test"},
		},
		Artifacts: []ArtifactRef{
			{ArtifactID: 42, Kind: "log", BlobPath: "/blobs/ab/blob.zst"},
		},
	}

	out, err := JSONL(exp, false)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("JSONL should end with newline: %q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("JSONL single session should be one line, got %q", out)
	}
	if !strings.HasPrefix(out, `{"schema_version":"1.0.0","session_id":"sess-1","host":"myhost","started_at":1707734400,"ended_at":1707734410,"events":[`) {
		t.Errorf("unexpected field order/shape: %q", out)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	for _, key := range []string{"schema_version", "session_id", "host", "started_at", "ended_at", "events", "artifacts"} {
		if _, ok := top[key]; !ok {
			t.Errorf("missing top-level field %q in %s", key, out)
		}
	}

	var events []map[string]json.RawMessage
	if err := json.Unmarshal(top["events"], &events); err != nil {
		t.Fatalf("unmarshal events: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events count = %d, want 2", len(events))
	}
	for _, key := range []string{"event_id", "seq", "started_at", "ended_at", "duration_ms", "exit_code", "cwd", "cmd"} {
		if _, ok := events[0][key]; !ok {
			t.Errorf("missing event field %q", key)
		}
	}
	var seq1, seq2 int
	if err := json.Unmarshal(events[0]["seq"], &seq1); err != nil || seq1 != 1 {
		t.Errorf("first event seq = %d (err %v), want 1 (sorted by seq)", seq1, err)
	}
	if err := json.Unmarshal(events[1]["seq"], &seq2); err != nil || seq2 != 2 {
		t.Errorf("second event seq = %d (err %v), want 2", seq2, err)
	}
	if string(events[0]["ended_at"]) != "null" || string(events[0]["duration_ms"]) != "null" {
		t.Errorf("expected null ended_at/duration_ms for event 1, got %s / %s", events[0]["ended_at"], events[0]["duration_ms"])
	}
	if string(events[1]["duration_ms"]) != "1200" || string(events[1]["exit_code"]) != "1" {
		t.Errorf("event 2 numbers wrong: duration=%s exit=%s", events[1]["duration_ms"], events[1]["exit_code"])
	}

	var artifacts []map[string]json.RawMessage
	if err := json.Unmarshal(top["artifacts"], &artifacts); err != nil {
		t.Fatalf("unmarshal artifacts: %v", err)
	}
	if len(artifacts) != 1 {
		t.Fatalf("artifacts count = %d, want 1", len(artifacts))
	}
	for _, key := range []string{"artifact_id", "kind", "blob_path"} {
		if _, ok := artifacts[0][key]; !ok {
			t.Errorf("missing artifact field %q", key)
		}
	}
}

func TestJSONLEmptyArraysAndNulls(t *testing.T) {
	exp := &SessionExport{
		SessionID: "empty-sess",
		Host:      "host",
		StartedAt: 1707734400,
	}
	out, err := JSONL(exp, false)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("expected single trailing newline: %q", out)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if string(top["ended_at"]) != "null" {
		t.Errorf("ended_at = %s, want null", top["ended_at"])
	}
	if string(top["events"]) != "[]" {
		t.Errorf("events = %s, want []", top["events"])
	}
	if string(top["artifacts"]) != "[]" {
		t.Errorf("artifacts = %s, want []", top["artifacts"])
	}
}

func TestJSONLRedacted(t *testing.T) {
	exp := &SessionExport{
		SessionID: "sess-redact",
		Host:      "myhost",
		StartedAt: 1707734400,
		Events: []EventExport{
			{EventID: 1, Seq: 1, StartedAt: 1707734400, ExitCode: 0, Cwd: "/tmp/1707734400.123", Cmd: "run at 1707734400.123"},
		},
	}
	out, err := JSONL(exp, true)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if string(top["session_id"]) != `"sess-redact"` || string(top["host"]) != `"myhost"` {
		t.Errorf("session/host should not be redacted: %s %s", top["session_id"], top["host"])
	}
	var events []struct {
		Cwd string `json:"cwd"`
		Cmd string `json:"cmd"`
	}
	if err := json.Unmarshal(top["events"], &events); err != nil {
		t.Fatalf("unmarshal events: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("events count = %d, want 1", len(events))
	}
	if events[0].Cmd != "run at <TS>" {
		t.Errorf("cmd = %q, want redacted %q", events[0].Cmd, "run at <TS>")
	}
	if events[0].Cwd != "/tmp/<TS>" {
		t.Errorf("cwd = %q, want redacted %q", events[0].Cwd, "/tmp/<TS>")
	}
}

func TestJSONLEscapingRoundTrip(t *testing.T) {
	cmd := "echo \"quoted\"\nprintf '<b>&'"
	cwd := "/tmp/a\"b"
	exp := &SessionExport{
		SessionID: "sess-esc",
		Host:      "host",
		StartedAt: 1707734400,
		Events: []EventExport{
			{EventID: 7, Seq: 1, StartedAt: 1707734400, ExitCode: 0, Cwd: cwd, Cmd: cmd},
		},
	}
	out, err := JSONL(exp, false)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("escaped JSONL must stay on one line: %q", out)
	}
	var top struct {
		Events []struct {
			Cwd string `json:"cwd"`
			Cmd string `json:"cmd"`
		} `json:"events"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(top.Events) != 1 || top.Events[0].Cmd != cmd || top.Events[0].Cwd != cwd {
		t.Errorf("round trip mismatch: got %+v want cmd=%q cwd=%q", top.Events, cmd, cwd)
	}
}

func seedExportFixture(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "export.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st := store.New(conn)

	// session a (started 100), session b (started 100), session early (50),
	// and an empty session (started 200, no events).
	sessions := []struct {
		id    string
		host  string
		start float64
	}{
		{"sess-b", "host-b", 1700000100},
		{"sess-a", "host-a", 1700000100},
		{"sess-early", "host-e", 1700000050},
		{"sess-empty", "host-empty", 1700000200},
	}
	for _, s := range sessions {
		if err := st.EnsureSession(s.id, s.host, "pts/0", "/home/u", s.start); err != nil {
			t.Fatalf("EnsureSession %s: %v", s.id, err)
		}
	}

	addEvent := func(sid string, seq int, ts float64, cmd string, cwd string, exit int) {
		cmdID, err := st.CmdID(cmd, ts)
		if err != nil {
			t.Fatalf("CmdID: %v", err)
		}
		_, err = st.InsertEvent(
			&store.PreEvent{Sid: sid, Seq: seq, Ts: ts, Cmd: cmd, Cwd: cwd, Tty: "pts/0", Host: "host"},
			&store.PostEvent{Sid: sid, Seq: seq, Ts: ts + 1, Exit: exit, DurMs: 1000, Pipe: []int{}},
			cmdID,
		)
		if err != nil {
			t.Fatalf("InsertEvent: %v", err)
		}
	}
	addEvent("sess-a", 2, 1700000102, "echo two", "/home/u", 0)
	addEvent("sess-a", 1, 1700000101, "make test", "/home/u", 0)
	addEvent("sess-b", 1, 1700000101, "pwd", "/home/u", 1)
	addEvent("sess-early", 1, 1700000051, "ls", "/tmp", 0)

	sha := "b1b2c3d4e5f6789012345678901234567890abcdef1234567890abcdef12345678"
	if _, err := conn.Exec(`INSERT INTO blobs (sha256, storage_path, byte_len, compression, created_at) VALUES (?, ?, 1, 'zstd', ?)`,
		sha, "/blobs/bb/"+sha+".zst", 1700000100.0); err != nil {
		t.Fatalf("insert blob: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO artifacts (created_at, kind, sha256, byte_len, blob_path, skeleton_hash, linked_session_id) VALUES (?, 'log', ?, 1, ?, ?, ?)`,
		1700000100.0, sha, "/blobs/bb/"+sha+".zst", artifact.SkeletonHash("x"), "sess-a"); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}
	return conn, path
}

func TestJSONLFromDB(t *testing.T) {
	conn, _ := seedExportFixture(t)
	defer conn.Close()

	exp, err := ExportSession(conn, "sess-a")
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if exp.EndedAt != nil {
		t.Errorf("session ended_at should be nil, got %v", *exp.EndedAt)
	}
	if len(exp.Events) != 2 || len(exp.Artifacts) != 1 {
		t.Fatalf("events=%d artifacts=%d, want 2/1", len(exp.Events), len(exp.Artifacts))
	}
	if exp.Events[0].Seq != 1 || exp.Events[1].Seq != 2 {
		t.Errorf("events not ordered by seq: %+v", exp.Events)
	}
	if exp.Events[0].EventID == 0 {
		t.Errorf("event_id not populated: %+v", exp.Events[0])
	}
	if exp.Events[0].EndedAt == nil || *exp.Events[0].EndedAt != 1700000102 {
		t.Errorf("event ended_at = %v, want 1700000102", exp.Events[0].EndedAt)
	}
	if exp.Events[0].DurationMs == nil || *exp.Events[0].DurationMs != 1000 {
		t.Errorf("duration_ms = %v, want 1000", exp.Events[0].DurationMs)
	}

	out, err := JSONL(exp, false)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if string(top["ended_at"]) != "null" {
		t.Errorf("session ended_at = %s, want null", top["ended_at"])
	}
	var arts []struct {
		ArtifactID int64  `json:"artifact_id"`
		Kind       string `json:"kind"`
		BlobPath   string `json:"blob_path"`
	}
	if err := json.Unmarshal(top["artifacts"], &arts); err != nil {
		t.Fatalf("unmarshal artifacts: %v", err)
	}
	if len(arts) != 1 || arts[0].Kind != "log" || !strings.HasPrefix(arts[0].BlobPath, "/blobs/bb/") || arts[0].ArtifactID == 0 {
		t.Errorf("artifact wrong: %+v", arts)
	}
}

func TestExportAllSessionsOrderAndJSONL(t *testing.T) {
	conn, _ := seedExportFixture(t)
	defer conn.Close()

	exps, err := ExportAllSessions(conn)
	if err != nil {
		t.Fatalf("ExportAllSessions: %v", err)
	}
	wantOrder := []string{"sess-early", "sess-a", "sess-b", "sess-empty"}
	if len(exps) != len(wantOrder) {
		t.Fatalf("got %d sessions, want %d", len(exps), len(wantOrder))
	}
	for i, want := range wantOrder {
		if exps[i].SessionID != want {
			t.Errorf("session[%d] = %q, want %q (order: started_at then session_id)", i, exps[i].SessionID, want)
		}
	}

	out, err := JSONLAll(exps, false)
	if err != nil {
		t.Fatalf("JSONLAll: %v", err)
	}
	if !strings.HasSuffix(out, "\n") {
		t.Fatalf("JSONLAll should end with newline")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != len(wantOrder) {
		t.Fatalf("JSONLAll lines = %d, want %d", len(lines), len(wantOrder))
	}
	for i, line := range lines {
		var rec map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("line %d invalid JSON: %v\n%s", i, err, line)
		}
		if string(rec["session_id"]) != `"`+wantOrder[i]+`"` {
			t.Errorf("line %d session_id = %s, want %s", i, rec["session_id"], wantOrder[i])
		}
	}
	// Empty session line must have empty arrays and null ended_at.
	var empty map[string]json.RawMessage
	if err := json.Unmarshal([]byte(lines[3]), &empty); err != nil {
		t.Fatalf("empty session invalid JSON: %v", err)
	}
	if string(empty["events"]) != "[]" || string(empty["artifacts"]) != "[]" || string(empty["ended_at"]) != "null" {
		t.Errorf("empty session shape wrong: events=%s artifacts=%s ended_at=%s", empty["events"], empty["artifacts"], empty["ended_at"])
	}

	// JSONLAll must also enforce ordering if callers pass sessions reversed.
	rev := []*SessionExport{exps[3], exps[2], exps[1], exps[0]}
	outRev, err := JSONLAll(rev, false)
	if err != nil {
		t.Fatalf("JSONLAll reversed: %v", err)
	}
	if outRev != out {
		t.Errorf("JSONLAll output depends on input order")
	}
}

func TestJSONLNonFiniteError(t *testing.T) {
	exp := &SessionExport{SessionID: "bad", Host: "host", StartedAt: math.Inf(1)}
	out, err := JSONL(exp, false)
	if err == nil {
		t.Fatal("JSONL: want marshal error for +Inf started_at")
	}
	if out != "" {
		t.Errorf("JSONL output on error = %q, want empty", out)
	}
}

func TestJSONLAllNonFiniteError(t *testing.T) {
	good := &SessionExport{SessionID: "good", Host: "host", StartedAt: 1}
	bad := &SessionExport{SessionID: "bad", Host: "host", StartedAt: math.Inf(1)}
	out, err := JSONLAll([]*SessionExport{good, bad}, false)
	if err == nil {
		t.Fatal("JSONLAll: want marshal error for +Inf started_at")
	}
	if out != "" {
		t.Errorf("JSONLAll output on error = %q, want empty (no partial output)", out)
	}
}

func TestJSONLAllNilSafe(t *testing.T) {
	out, err := JSONLAll([]*SessionExport{nil}, false)
	if err != nil {
		t.Fatalf("JSONLAll(nil only): %v", err)
	}
	if out != "" {
		t.Errorf("JSONLAll(nil only) = %q, want empty", out)
	}

	exps := []*SessionExport{
		nil,
		{SessionID: "sess-x", Host: "host", StartedAt: 10},
		nil,
	}
	out, err = JSONLAll(exps, false)
	if err != nil {
		t.Fatalf("JSONLAll with nils: %v", err)
	}
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("JSONLAll with nils: expected one line, got %q", out)
	}
	var rec struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &rec); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if rec.SessionID != "sess-x" {
		t.Errorf("session_id = %q, want sess-x", rec.SessionID)
	}
}

func TestExitCodeNullAndZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	st := store.New(conn)
	if err := st.EnsureSession("exit-sess", "host", "pts/0", "/home/u", 1700000000); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	cmdNull, err := st.CmdID("imported cmd", 1700000001)
	if err != nil {
		t.Fatalf("CmdID: %v", err)
	}
	cmdZero, err := st.CmdID("true", 1700000002)
	if err != nil {
		t.Fatalf("CmdID: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO events (session_id, seq, started_at, ended_at, duration_ms, exit_code, cwd, cmd_id) VALUES (?, 1, ?, ?, ?, NULL, ?, ?)`,
		"exit-sess", 1700000001.0, 1700000001.5, int64(500), "/home/u", cmdNull); err != nil {
		t.Fatalf("insert null exit event: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO events (session_id, seq, started_at, ended_at, duration_ms, exit_code, cwd, cmd_id) VALUES (?, 2, ?, ?, ?, 0, ?, ?)`,
		"exit-sess", 1700000002.0, 1700000002.25, int64(250), "/home/u", cmdZero); err != nil {
		t.Fatalf("insert zero exit event: %v", err)
	}

	exp, err := ExportSession(conn, "exit-sess")
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if len(exp.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(exp.Events))
	}
	if !exp.Events[0].ExitCodeNull {
		t.Errorf("event 1 (SQL NULL) ExitCodeNull = false, want true")
	}
	if exp.Events[1].ExitCodeNull || exp.Events[1].ExitCode != 0 {
		t.Errorf("event 2 (genuine 0) = %+v, want exit 0 non-null", exp.Events[1])
	}

	out, err := JSONL(exp, false)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	var top struct {
		Events []map[string]json.RawMessage `json:"events"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(top.Events) != 2 {
		t.Fatalf("JSONL events = %d, want 2", len(top.Events))
	}
	if string(top.Events[0]["exit_code"]) != "null" {
		t.Errorf("event 1 exit_code = %s, want null", top.Events[0]["exit_code"])
	}
	if string(top.Events[1]["exit_code"]) != "0" {
		t.Errorf("event 2 exit_code = %s, want 0", top.Events[1]["exit_code"])
	}

	md := Markdown(exp, false)
	if !strings.Contains(md, "[1] exit=0  imported cmd") {
		t.Errorf("markdown null exit should render exit=0: %s", md)
	}
	if !strings.Contains(md, "[2] exit=0  true") {
		t.Errorf("markdown zero exit missing: %s", md)
	}
}

func TestExportSessionNewest10000Events(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	st := store.New(conn)
	if err := st.EnsureSession("big-sess", "host", "pts/0", "/home/u", 1700000000); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	cmdID, err := st.CmdID("echo loop", 1700000001)
	if err != nil {
		t.Fatalf("CmdID: %v", err)
	}
	tx, err := conn.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	for seq := 1; seq <= 10005; seq++ {
		ts := 1700000000.0 + float64(seq)
		if _, err := tx.Exec(`INSERT INTO events (session_id, seq, started_at, ended_at, duration_ms, exit_code, cwd, cmd_id) VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
			"big-sess", seq, ts, ts, int64(100), "/home/u", cmdID); err != nil {
			t.Fatalf("insert event %d: %v", seq, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	exp, err := ExportSession(conn, "big-sess")
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if len(exp.Events) != 10000 {
		t.Fatalf("events = %d, want 10000", len(exp.Events))
	}
	if exp.Events[0].Seq != 6 || exp.Events[9999].Seq != 10005 {
		t.Errorf("newest-10000 range = %d..%d, want 6..10005", exp.Events[0].Seq, exp.Events[9999].Seq)
	}
	for i := 1; i < len(exp.Events); i++ {
		if exp.Events[i].Seq <= exp.Events[i-1].Seq {
			t.Fatalf("events not ascending at %d: %d then %d", i, exp.Events[i-1].Seq, exp.Events[i].Seq)
		}
	}
	if exp.Events[0].Seq != 6 {
		t.Errorf("first seq = %d, want 6", exp.Events[0].Seq)
	}
}

func TestNullArtifactKindPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	st := store.New(conn)
	if err := st.EnsureSession("art-sess", "host", "pts/0", "/home/u", 1700000000); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	sha := "d1d2c3d4e5f6789012345678901234567890abcdef1234567890abcdef12345678"
	if _, err := conn.Exec(`INSERT INTO blobs (sha256, storage_path, byte_len, compression, created_at) VALUES (?, ?, 1, 'zstd', ?)`,
		sha, "/blobs/dd/"+sha+".zst", 1700000000.0); err != nil {
		t.Fatalf("insert blob: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO artifacts (created_at, kind, sha256, byte_len, blob_path, skeleton_hash, linked_session_id) VALUES (?, NULL, ?, 1, ?, ?, ?)`,
		1700000000.0, sha, "/blobs/dd/"+sha+".zst", artifact.SkeletonHash("x"), "art-sess"); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}

	exp, err := ExportSession(conn, "art-sess")
	if err != nil {
		t.Fatalf("ExportSession: %v", err)
	}
	if len(exp.Artifacts) != 1 {
		t.Fatalf("artifacts = %d, want 1 (NULL kind row must be preserved)", len(exp.Artifacts))
	}
	if exp.Artifacts[0].Kind != "" {
		t.Errorf("Kind = %q, want empty string for NULL", exp.Artifacts[0].Kind)
	}

	out, err := JSONL(exp, false)
	if err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	var top struct {
		Artifacts []map[string]json.RawMessage `json:"artifacts"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSuffix(out, "\n")), &top); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(top.Artifacts) != 1 || string(top.Artifacts[0]["kind"]) != `""` {
		t.Errorf("JSONL artifacts = %v, want one row with empty-string kind", top.Artifacts)
	}
}
