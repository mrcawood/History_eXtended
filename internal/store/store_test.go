package store

import (
	"path/filepath"
	"testing"

	"github.com/mrcawood/History_eXtended/internal/db"
)

func TestCmdID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()
	st := New(conn)

	id1, err := st.CmdID("make test", 1700000000)
	if err != nil {
		t.Fatalf("CmdID: %v", err)
	}
	if id1 <= 0 {
		t.Errorf("cmd_id = %d", id1)
	}
	// Same cmd returns same id
	id2, _ := st.CmdID("make test", 1700000000)
	if id1 != id2 {
		t.Errorf("dedupe: id1=%d id2=%d", id1, id2)
	}
}

func TestInsertEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()
	st := New(conn)

	pre := &PreEvent{Sid: "s1", Seq: 1, Ts: 1700000000, Cmd: "ls", Cwd: "/x", Tty: "pts/0", Host: "h"}
	post := &PostEvent{Sid: "s1", Seq: 1, Ts: 1700000001, Exit: 0, DurMs: 1000, Pipe: []int{}}
	cmdID, _ := st.CmdID(pre.Cmd, pre.Ts)
	if err := st.EnsureSession(pre.Sid, pre.Host, pre.Tty, pre.Cwd, pre.Ts); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}

	inserted, err := st.InsertEvent(pre, post, cmdID)
	if err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}
	if !inserted {
		t.Error("InsertEvent: want true")
	}
	// Duplicate (same session, seq)
	inserted2, _ := st.InsertEvent(pre, post, cmdID)
	if inserted2 {
		t.Error("duplicate InsertEvent: want false")
	}
}

func TestPinSession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()
	st := New(conn)

	pre := &PreEvent{Sid: "pin-s1", Seq: 1, Ts: 1700000000, Cmd: "ls", Cwd: "/x", Tty: "pts/0", Host: "h"}
	post := &PostEvent{Sid: "pin-s1", Seq: 1, Ts: 1700000001, Exit: 0, DurMs: 1000, Pipe: []int{}}
	cmdID, _ := st.CmdID(pre.Cmd, pre.Ts)
	if err := st.EnsureSession(pre.Sid, pre.Host, pre.Tty, pre.Cwd, pre.Ts); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	if _, err := st.InsertEvent(pre, post, cmdID); err != nil {
		t.Fatalf("InsertEvent: %v", err)
	}

	if err := st.PinSession("pin-s1"); err != nil {
		t.Fatalf("PinSession: %v", err)
	}
	var pinned int
	err = conn.QueryRow("SELECT pinned FROM sessions WHERE session_id = 'pin-s1'").Scan(&pinned)
	if err != nil {
		t.Fatalf("SELECT pinned: %v", err)
	}
	if pinned != 1 {
		t.Errorf("pinned = %d, want 1", pinned)
	}
}

func TestUpdateSessionEndedSkipsNoop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	conn, err := db.Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = conn.Close() }()
	st := New(conn)
	if err := st.EnsureSession("noop-s1", "h", "pts/0", "/x", 1700000000); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	if err := st.UpdateSessionEnded("noop-s1", 1700000001); err != nil {
		t.Fatalf("UpdateSessionEnded: %v", err)
	}
	var before int64
	if err := conn.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateSessionEnded("noop-s1", 1700000001); err != nil {
		t.Fatalf("repeat UpdateSessionEnded: %v", err)
	}
	var after int64
	if err := conn.QueryRow("SELECT total_changes()").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("no-op UpdateSessionEnded wrote rows: total_changes %d -> %d", before, after)
	}
	if err := st.UpdateSessionEnded("noop-s1", 1700000002); err != nil {
		t.Fatalf("UpdateSessionEnded change: %v", err)
	}
	if err := conn.QueryRow("SELECT total_changes()").Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after == before {
		t.Error("UpdateSessionEnded with a new value did not write")
	}
}
