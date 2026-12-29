package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrcawood/History_eXtended/internal/artifact"
	"github.com/mrcawood/History_eXtended/internal/db"
	"github.com/mrcawood/History_eXtended/internal/store"
)

func TestParseExportArgs(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    exportOpts
		wantErr bool
	}{
		{name: "defaults", args: nil, want: exportOpts{format: "markdown"}},
		{name: "jsonl session", args: []string{"--format", "jsonl", "--session", "s1"}, want: exportOpts{format: "jsonl", sessionID: "s1", hasSession: true}},
		{name: "short session flag", args: []string{"-s", "s1", "--format=jsonl"}, want: exportOpts{format: "jsonl", sessionID: "s1", hasSession: true}},
		{name: "jsonl all", args: []string{"--format", "jsonl", "--all"}, want: exportOpts{format: "jsonl", all: true}},
		{name: "jsonl all redacted", args: []string{"--all", "--redacted", "--format=jsonl"}, want: exportOpts{format: "jsonl", all: true, redact: true}},
		{name: "markdown last redacted", args: []string{"--last", "--redacted"}, want: exportOpts{format: "markdown", useLast: true, redact: true}},
		{name: "unknown format", args: []string{"--format", "xml", "--last"}, wantErr: true},
		{name: "missing format value", args: []string{"--last", "--format"}, wantErr: true},
		{name: "format followed by flag", args: []string{"--last", "--format", "--all"}, wantErr: true},
		{name: "empty format", args: []string{"--format=", "--last"}, wantErr: true},
		{name: "all with markdown", args: []string{"--all"}, wantErr: true},
		{name: "all with markdown format", args: []string{"--format", "markdown", "--all"}, wantErr: true},
		{name: "all with session", args: []string{"--format", "jsonl", "--all", "--session", "s1"}, wantErr: true},
		{name: "all with last", args: []string{"--format", "jsonl", "--all", "--last"}, wantErr: true},
		{name: "session missing value", args: []string{"--session"}, wantErr: true},
		{name: "redact typo", args: []string{"--format", "jsonl", "--redact", "--last"}, wantErr: true},
		{name: "unknown option", args: []string{"--bogus-flag"}, wantErr: true},
		{name: "stray positional arg", args: []string{"--last", "extra"}, wantErr: true},
		{name: "all with empty session", args: []string{"--format", "jsonl", "--all", "--session", ""}, wantErr: true},
		{name: "empty session id", args: []string{"--session", ""}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseExportArgs(tt.args)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseExportArgs(%v) = %+v, want error", tt.args, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseExportArgs(%v): %v", tt.args, err)
			}
			if got != tt.want {
				t.Errorf("parseExportArgs(%v) = %+v, want %+v", tt.args, got, tt.want)
			}
		})
	}
}

// buildHxForExportTest builds the hx binary into a temp dir so tests never
// write into the repository worktree.
func buildHxForExportTest(t *testing.T) string {
	t.Helper()
	for d := wdForTest(); d != "" && d != filepath.Dir(d); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			exe := filepath.Join(t.TempDir(), "hx")
			cmd := exec.Command("go", "build", "-tags", "sqlite_fts5", "-o", exe, "./cmd/hx")
			cmd.Dir = d
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build hx: %v\n%s", err, out)
			}
			return exe
		}
	}
	t.Fatalf("could not locate go.mod from %s", wdForTest())
	return ""
}

func wdForTest() string {
	wd, _ := os.Getwd()
	return wd
}

func runHxSplit(t *testing.T, exe string, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code = 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			code = 1
		}
	}
	return outBuf.String(), errBuf.String(), code
}

func TestCLIExportArgErrorsNoStdout(t *testing.T) {
	exe := buildHxForExportTest(t)
	cases := []struct {
		name string
		args []string
	}{
		{"unknown format", []string{"export", "--format", "xml", "--last"}},
		{"missing format value", []string{"export", "--last", "--format"}},
		{"all with markdown", []string{"export", "--all"}},
		{"all with markdown explicit", []string{"export", "--format", "markdown", "--all"}},
		{"all with session", []string{"export", "--format", "jsonl", "--all", "--session", "s1"}},
		{"all with last", []string{"export", "--format", "jsonl", "--all", "--last"}},
		{"redact typo", []string{"export", "--format", "jsonl", "--redact", "--last"}},
		{"unknown option", []string{"export", "--bogus-flag"}},
		{"stray argument", []string{"export", "--last", "extra"}},
		{"all with empty session", []string{"export", "--format", "jsonl", "--all", "--session", ""}},
		{"empty session id", []string{"export", "--session", ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runHxSplit(t, exe, []string{"HX_DB_PATH=" + filepath.Join(t.TempDir(), "absent.db")}, tc.args...)
			if code == 0 {
				t.Errorf("exit code = 0, want nonzero; stdout=%q stderr=%q", stdout, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout should be empty on argument error, got %q", stdout)
			}
			if !strings.Contains(stderr, "hx export:") {
				t.Errorf("stderr should contain usage error, got %q", stderr)
			}
		})
	}
}

func seedCLIExportDB(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hx.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer conn.Close()
	st := store.New(conn)

	for _, s := range []struct {
		id    string
		host  string
		start float64
	}{
		{"cli-s2", "host-2", 1700000100},
		{"cli-s1", "host-1", 1700000100},
	} {
		if err := st.EnsureSession(s.id, s.host, "pts/0", "/home/u", s.start); err != nil {
			t.Fatalf("EnsureSession: %v", err)
		}
	}
	cmdID, err := st.CmdID("echo \"hi\"", 1700000101)
	if err != nil {
		t.Fatalf("CmdID: %v", err)
	}
	if _, err := st.InsertEvent(
		&store.PreEvent{Sid: "cli-s1", Seq: 1, Ts: 1700000101, Cmd: "echo \"hi\"", Cwd: "/home/u", Tty: "pts/0", Host: "host-1"},
		&store.PostEvent{Sid: "cli-s1", Seq: 1, Ts: 1700000102, Exit: 0, DurMs: 1000, Pipe: []int{}},
		cmdID,
	); err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}
	sha := "c1c2c3d4e5f6789012345678901234567890abcdef1234567890abcdef12345678"
	if _, err := conn.Exec(`INSERT INTO blobs (sha256, storage_path, byte_len, compression, created_at) VALUES (?, ?, 1, 'zstd', ?)`,
		sha, "/blobs/cc/"+sha+".zst", 1700000100.0); err != nil {
		t.Fatalf("insert blob: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO artifacts (created_at, kind, sha256, byte_len, blob_path, skeleton_hash, linked_session_id) VALUES (?, 'log', ?, 1, ?, ?, ?)`,
		1700000100.0, sha, "/blobs/cc/"+sha+".zst", artifact.SkeletonHash("x"), "cli-s1"); err != nil {
		t.Fatalf("insert artifact: %v", err)
	}
	return path
}

func TestCLIExportJSONLStdout(t *testing.T) {
	exe := buildHxForExportTest(t)
	dbPath := seedCLIExportDB(t)
	env := []string{"HX_DB_PATH=" + dbPath}

	// Single session JSONL.
	stdout, stderr, code := runHxSplit(t, exe, env, "export", "--session", "cli-s1", "--format", "jsonl")
	if code != 0 {
		t.Fatalf("export jsonl exit=%d stderr=%s", code, stderr)
	}
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("expected one JSONL line, got %q", stdout)
	}
	var rec map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSuffix(stdout, "\n")), &rec); err != nil {
		t.Fatalf("invalid JSONL: %v\n%s", err, stdout)
	}
	if string(rec["schema_version"]) != `"1.0.0"` || string(rec["session_id"]) != `"cli-s1"` {
		t.Errorf("unexpected record header: %s %s", rec["schema_version"], rec["session_id"])
	}

	// Markdown remains the default format.
	mdOut, mdErr, mdCode := runHxSplit(t, exe, env, "export", "--session", "cli-s1")
	if mdCode != 0 {
		t.Fatalf("export markdown exit=%d stderr=%s", mdCode, mdErr)
	}
	if !strings.Contains(mdOut, "# Session Export") {
		t.Errorf("default markdown output missing header: %s", mdOut)
	}

	// --all emits one line per session, deterministically ordered by started_at then session_id.
	allOut, allErr, allCode := runHxSplit(t, exe, env, "export", "--format", "jsonl", "--all")
	if allCode != 0 {
		t.Fatalf("export --all exit=%d stderr=%s", allCode, allErr)
	}
	lines := strings.Split(strings.TrimSuffix(allOut, "\n"), "\n")
	if len(lines) != 2 || !strings.HasSuffix(allOut, "\n") {
		t.Fatalf("expected 2 JSONL lines with trailing newline, got %q", allOut)
	}
	var ids []string
	for _, line := range lines {
		var r struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("invalid JSONL line %q: %v", line, err)
		}
		ids = append(ids, r.SessionID)
	}
	if strings.Join(ids, ",") != "cli-s1,cli-s2" {
		t.Errorf("--all order = %v, want [cli-s1 cli-s2]", ids)
	}
}

func TestCLIExportJSONLMarshalErrorNoStdout(t *testing.T) {
	exe := buildHxForExportTest(t)
	path := filepath.Join(t.TempDir(), "hx.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	st := store.New(conn)
	if err := st.EnsureSession("good-sess", "host", "pts/0", "/home/u", 1700000001); err != nil {
		t.Fatalf("EnsureSession good: %v", err)
	}
	// SQLite stores 9e999 as +Inf, which encoding/json refuses to marshal.
	if _, err := conn.Exec(`INSERT INTO sessions (session_id, started_at, host) VALUES ('bad-sess', 9e999, 'host')`); err != nil {
		t.Fatalf("insert non-finite session: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}
	env := []string{"HX_DB_PATH=" + path}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"single", []string{"export", "--session", "bad-sess", "--format", "jsonl"}},
		{"all", []string{"export", "--format", "jsonl", "--all"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runHxSplit(t, exe, env, tc.args...)
			if code == 0 {
				t.Errorf("exit code = 0, want nonzero; stdout=%q stderr=%q", stdout, stderr)
			}
			if stdout != "" {
				t.Errorf("stdout should be empty on marshal error (no partial JSONL), got %q", stdout)
			}
			if !strings.Contains(stderr, "hx export:") {
				t.Errorf("stderr should contain export error, got %q", stderr)
			}
		})
	}
}
