package db

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMigrateImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")

	conn, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()

	// Verify M7 columns exist on events
	var count int
	err = conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('events') WHERE name='origin'").Scan(&count)
	if err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	if count != 1 {
		t.Errorf("events.origin missing: got %d", count)
	}

	// Verify import tables exist
	var dummy int
	err = conn.QueryRow("SELECT 1 FROM sqlite_master WHERE type='table' AND name='import_batches'").Scan(&dummy)
	if err != nil {
		t.Error("import_batches table missing:", err)
	}
	err = conn.QueryRow("SELECT 1 FROM sqlite_master WHERE type='table' AND name='import_dedup'").Scan(&dummy)
	if err != nil {
		t.Error("import_dedup table missing:", err)
	}
}

func TestMigrateImportIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test2.db")

	// Open twice to ensure migration is idempotent
	conn1, err := Open(path)
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	if closeErr := conn1.Close(); closeErr != nil {
		t.Logf("Warning: failed to close database 1: %v", closeErr)
	}

	conn2, err := Open(path)
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	if closeErr := conn2.Close(); closeErr != nil {
		t.Logf("Warning: failed to close database 2: %v", closeErr)
	}

	// Clean up temp file for Windows compatibility
	if err := os.Remove(path); err != nil {
		t.Logf("Warning: failed to remove temp file: %v", err)
	}
}

func TestMigrateSync(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")

	conn, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()

	var dummy int
	err = conn.QueryRow(`SELECT 1 FROM sqlite_master WHERE type='table' AND name='sync_published_tombstones'`).Scan(&dummy)
	if err != nil {
		t.Fatalf("sync_published_tombstones table missing: %v", err)
	}

	// PublishManifest queries this table on every push; must not error when empty.
	rows, err := conn.Query(`
		SELECT tombstone_id FROM sync_published_tombstones
		WHERE vault_id = ? AND node_id = ? ORDER BY tombstone_id
	`, "vault", "node")
	if err != nil {
		t.Fatalf("query sync_published_tombstones: %v", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Err() != nil {
		t.Fatalf("rows: %v", rows.Err())
	}
}

func TestOpenPragmas(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pragmas.db")
	conn, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = conn.Close() }()

	var journalMode string
	if err := conn.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Errorf("journal_mode = %q, want wal", journalMode)
	}
	var synchronous int
	if err := conn.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatalf("synchronous: %v", err)
	}
	if synchronous != 1 {
		t.Errorf("synchronous = %d, want 1 (NORMAL)", synchronous)
	}
	var busyTimeout int
	if err := conn.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("busy_timeout: %v", err)
	}
	if busyTimeout < 5000 {
		t.Errorf("busy_timeout = %d, want >= 5000", busyTimeout)
	}
	var tempStore int
	if err := conn.QueryRow("PRAGMA temp_store").Scan(&tempStore); err != nil {
		t.Fatalf("temp_store: %v", err)
	}
	if tempStore != 2 {
		t.Errorf("temp_store = %d, want 2 (MEMORY)", tempStore)
	}
}

func TestMigratePinned(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.db")

	conn, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			t.Logf("Warning: failed to close database: %v", closeErr)
		}
	}()

	var count int
	err = conn.QueryRow("SELECT COUNT(*) FROM pragma_table_info('sessions') WHERE name='pinned'").Scan(&count)
	if err != nil {
		t.Fatalf("pragma_table_info: %v", err)
	}
	if count != 1 {
		t.Errorf("sessions.pinned missing: got %d", count)
	}
}
