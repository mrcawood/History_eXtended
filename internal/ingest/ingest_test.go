package ingest

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/mrcawood/History_eXtended/internal/db"
	"github.com/mrcawood/History_eXtended/internal/store"
)

const fixtureTwoPairs = `{"t":"pre","ts":1707734400.1,"sid":"s1","seq":1,"cmd":"echo hi","cwd":"/home/u","tty":"pts/0","host":"host1"}
{"t":"post","ts":1707734400.5,"sid":"s1","seq":1,"exit":0,"dur_ms":400,"pipe":[]}
{"t":"pre","ts":1707734401.0,"sid":"s1","seq":2,"cmd":"pwd","cwd":"/home/u","tty":"pts/0","host":"host1"}
{"t":"post","ts":1707734401.1,"sid":"s1","seq":2,"exit":0,"dur_ms":100,"pipe":[]}
`

func openTestDB(t *testing.T) (*sql.DB, *store.Store) {
	t.Helper()
	conn, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, store.New(conn)
}

func totalChanges(t *testing.T, conn *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := conn.QueryRow("SELECT total_changes()").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	spoolPath := filepath.Join(dir, "events.jsonl")

	if err := os.MkdirAll(filepath.Dir(spoolPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spoolPath, []byte(fixtureTwoPairs), 0644); err != nil {
		t.Fatal(err)
	}

	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()

	st := store.New(conn)
	n, err := Run(st, spoolPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Errorf("want 2 inserted, got %d", n)
	}

	// Idempotency: run again, should still have 2 (no new inserts, no duplicate rows)
	n2, err := Run(st, spoolPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n2 != 0 {
		t.Errorf("replay: want 0 new, got %d", n2)
	}

	var count int
	if err := conn.QueryRow("SELECT COUNT(*) FROM events").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("events count want 2, got %d", count)
	}
}

func TestIngesterOnlyProcessesNewLines(t *testing.T) {
	conn, st := openTestDB(t)
	spoolPath := filepath.Join(t.TempDir(), "events.jsonl")
	pair1 := `{"t":"pre","ts":1,"sid":"s1","seq":1,"cmd":"echo one","cwd":"/x","tty":"pts/0","host":"h"}
{"t":"post","ts":2,"sid":"s1","seq":1,"exit":0,"dur_ms":1,"pipe":[]}
`
	if err := os.WriteFile(spoolPath, []byte(pair1), 0644); err != nil {
		t.Fatal(err)
	}
	ing := NewIngester()
	n, err := ing.Run(st, spoolPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("first poll: want 1, got %d", n)
	}
	offset := ing.Offset
	changes := totalChanges(t, conn)
	n, err = ing.Run(st, spoolPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("unchanged poll: want 0, got %d", n)
	}
	if got := totalChanges(t, conn); got != changes {
		t.Errorf("unchanged poll performed DB writes: total_changes %d -> %d", changes, got)
	}
	if ing.Offset != offset {
		t.Errorf("offset moved on unchanged poll: %d -> %d", offset, ing.Offset)
	}

	f, err := os.OpenFile(spoolPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"t":"pre","ts":3,"sid":"s1","seq":2,"cmd":"echo two","cwd":"/x","tty":"pts/0","host":"h"}
{"t":"post","ts":4,"sid":"s1","seq":2,"exit":0,"dur_ms":1,"pipe":[]}
`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	n, err = ing.Run(st, spoolPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("append poll: want 1, got %d", n)
	}
	var count int
	if err := conn.QueryRow("SELECT COUNT(*) FROM events").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Errorf("events count want 2, got %d", count)
	}
}

func TestIngesterPairsAcrossPolls(t *testing.T) {
	_, st := openTestDB(t)
	spoolPath := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(spoolPath, []byte(`{"t":"pre","ts":10,"sid":"s2","seq":1,"cmd":"sleep 5","cwd":"/x","tty":"pts/0","host":"h"}
`), 0644); err != nil {
		t.Fatal(err)
	}
	ing := NewIngester()
	if n, err := ing.Run(st, spoolPath, nil); err != nil || n != 0 {
		t.Fatalf("pre-only poll: n=%d err=%v, want 0 nil", n, err)
	}
	f, err := os.OpenFile(spoolPath, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"t":"post","ts":15,"sid":"s2","seq":1,"exit":0,"dur_ms":5000,"pipe":[]}
`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	n, err := ing.Run(st, spoolPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("post poll: want 1 inserted, got %d", n)
	}
}

func TestIngesterHandlesPartialLineAndTruncation(t *testing.T) {
	_, st := openTestDB(t)
	spoolPath := filepath.Join(t.TempDir(), "events.jsonl")
	line := `{"t":"pre","ts":20,"sid":"s3","seq":1,"cmd":"ls","cwd":"/x","tty":"pts/0","host":"h"}`
	if err := os.WriteFile(spoolPath, []byte(line[:10]), 0644); err != nil {
		t.Fatal(err)
	}
	ing := NewIngester()
	if n, err := ing.Run(st, spoolPath, nil); err != nil || n != 0 {
		t.Fatalf("partial line poll: n=%d err=%v, want 0 nil", n, err)
	}
	if ing.Offset != 0 {
		t.Errorf("offset advanced over partial line: %d", ing.Offset)
	}
	// Complete the line and append post, then replace the file with a shorter
	// spool to simulate tmpfs reset or rotation.
	full := line + "\n" + `{"t":"post","ts":21,"sid":"s3","seq":1,"exit":0,"dur_ms":1,"pipe":[]}` + "\n"
	if err := os.WriteFile(spoolPath, []byte(full), 0644); err != nil {
		t.Fatal(err)
	}
	if n, err := ing.Run(st, spoolPath, nil); err != nil || n != 1 {
		t.Fatalf("completed pair poll: n=%d err=%v, want 1 nil", n, err)
	}
	shortPair := `{"t":"pre","ts":30,"sid":"q","seq":1,"cmd":"x"}
{"t":"post","ts":31,"sid":"q","seq":1}
`
	if err := os.WriteFile(spoolPath, []byte(shortPair), 0644); err != nil {
		t.Fatal(err)
	}
	if n, err := ing.Run(st, spoolPath, nil); err != nil || n != 1 {
		t.Fatalf("truncated spool poll: n=%d err=%v, want 1 nil", n, err)
	}
}
