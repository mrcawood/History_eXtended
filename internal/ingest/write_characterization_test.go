//go:build linux

package ingest

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrcawood/History_eXtended/internal/db"
	"github.com/mrcawood/History_eXtended/internal/store"
)

type selfIO struct {
	writeBytes int64
	syscw      int64
}

func readSelfIO(t *testing.T) selfIO {
	t.Helper()
	return readSelfIOForPid(t, os.Getpid())
}

func readSelfIOForPid(t *testing.T, pid int) selfIO {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "io"))
	if err != nil {
		t.Skipf("needs Linux /proc/<pid>/io: %v", err)
	}
	var out selfIO
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		v, err := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(parts[0]) {
		case "write_bytes":
			out.writeBytes = v
		case "syscw":
			out.syscw = v
		}
	}
	return out
}

func spoolFixture(n int) []byte {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString(`{"t":"pre","ts":1700000000,"sid":"s1","seq":`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`,"cmd":"echo hi","cwd":"/home/u","tty":"pts/0","host":"host1"}`)
		b.WriteString("\n")
		b.WriteString(`{"t":"post","ts":1700000001,"sid":"s1","seq":`)
		b.WriteString(strconv.Itoa(i))
		b.WriteString(`,"exit":0,"dur_ms":100,"pipe":[]}`)
		b.WriteString("\n")
	}
	return []byte(b.String())
}

func openIngestFixture(t *testing.T, data []byte) *ingestEnv {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	spoolPath := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(spoolPath, data, 0644); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &ingestEnv{conn: conn, store: store.New(conn), spoolPath: spoolPath}
}

type ingestEnv struct {
	conn      *sql.DB
	store     *store.Store
	spoolPath string
}

func TestIngestIdleHelperProcess(t *testing.T) {
	if os.Getenv("HX_WANT_IDLE_HELPER") != "1" {
		return
	}
	dbPath := os.Getenv("HX_HELPER_DB")
	spoolPath := os.Getenv("HX_HELPER_SPOOL")
	readyPath := os.Getenv("HX_HELPER_READY")
	conn, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(conn)
	ing := NewIngester()
	if n, err := ing.Run(st, spoolPath, nil); err != nil || n != 2 {
		t.Fatalf("helper first ingest: n=%d err=%v", n, err)
	}
	if err := os.WriteFile(readyPath, []byte("ready"), 0644); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if n, err := ing.Run(st, spoolPath, nil); err != nil || n != 0 {
			t.Fatalf("helper idle poll %d: n=%d err=%v", i, n, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	os.Exit(0)
}

func TestCharacterizationIdlePollPerformsZeroWrites(t *testing.T) {
	// Run the idle polls in a dedicated process so the Go test harness cannot
	// add writes to the measured window.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "state.db")
	spoolPath := filepath.Join(dir, "events.jsonl")
	readyPath := filepath.Join(dir, "ready")
	if err := os.WriteFile(spoolPath, spoolFixture(2), 0644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestIngestIdleHelperProcess$")
	cmd.Env = append(os.Environ(),
		"HX_WANT_IDLE_HELPER=1",
		"HX_HELPER_DB="+dbPath,
		"HX_HELPER_SPOOL="+spoolPath,
		"HX_HELPER_READY="+readyPath,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatal("helper did not become ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	start := readSelfIOForPid(t, cmd.Process.Pid)
	time.Sleep(1200 * time.Millisecond)
	end := readSelfIOForPid(t, cmd.Process.Pid)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("helper failed: %v", err)
	}
	deltaBytes := end.writeBytes - start.writeBytes
	deltaSyscw := end.syscw - start.syscw
	t.Logf("idle poll deltas: write_bytes=%d syscw=%d", deltaBytes, deltaSyscw)
	if deltaBytes != 0 || deltaSyscw != 0 {
		t.Fatalf("unchanged poll wrote: write_bytes=%d syscw=%d, want 0", deltaBytes, deltaSyscw)
	}
}

func TestCharacterizationAmplificationBoundedAndLinear(t *testing.T) {
	ratios := map[int]float64{}
	for _, n := range []int{200, 800} {
		data := spoolFixture(n)
		env := openIngestFixture(t, data)
		start := readSelfIO(t)
		ing := NewIngester()
		if inserted, err := ing.Run(env.store, env.spoolPath, nil); err != nil || inserted != n {
			t.Fatalf("ingest %d: inserted=%d err=%v", n, inserted, err)
		}
		end := readSelfIO(t)
		written := end.writeBytes - start.writeBytes
		ratio := float64(written) / float64(len(data))
		ratios[n] = ratio
		t.Logf("n=%d payload=%d written=%d ratio=%.2fx", n, len(data), written, ratio)
		if ratio > 25.0 {
			t.Fatalf("n=%d amplification %.2fx exceeds 25x budget", n, ratio)
		}
	}
	if ratios[800] > ratios[200]*2.0 && ratios[800] > 10.0 {
		t.Fatalf("amplification not linear: n200=%.2fx n800=%.2fx", ratios[200], ratios[800])
	}
}
