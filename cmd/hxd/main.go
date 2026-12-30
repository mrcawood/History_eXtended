// hxd: ingestion daemon for hx.
// Tails spool, pairs pre/post events, batch-inserts into SQLite.

package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mrcawood/History_eXtended/internal/config"
	"github.com/mrcawood/History_eXtended/internal/db"
	"github.com/mrcawood/History_eXtended/internal/ingest"
	"github.com/mrcawood/History_eXtended/internal/retention"
	"github.com/mrcawood/History_eXtended/internal/spool"
	"github.com/mrcawood/History_eXtended/internal/store"
)

func dbPath() string {
	c, err := config.Load()
	if err == nil {
		return c.DbPath
	}
	if v := os.Getenv("HX_DB_PATH"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "hx", "hx.db")
}

func spoolDir() string {
	c, err := config.Load()
	if err == nil {
		return c.SpoolDir
	}
	if v := os.Getenv("HX_SPOOL_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "hx", "spool")
}

func pidPath() string {
	c, err := config.Load()
	if err == nil {
		return filepath.Join(filepath.Dir(c.DbPath), "hxd.pid")
	}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		return filepath.Join(v, "hx", "hxd.pid")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "hx", "hxd.pid")
}

func writePid(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(fmt.Sprintf("%d", os.Getpid())), 0644)
}

func main() {
	dbc, err := db.Open(dbPath())
	if err != nil {
		_, _ = os.Stderr.WriteString("hxd: " + err.Error() + "\n")
		os.Exit(1)
	}
	defer func() { _ = dbc.Close() }()

	if err := writePid(pidPath()); err != nil {
		_, _ = os.Stderr.WriteString("hxd: cannot write pid file: " + err.Error() + "\n")
		os.Exit(1)
	}
	defer func() { _ = os.Remove(pidPath()) }()

	st := store.New(dbc)
	eventsPath := spool.EventsPath(spoolDir())
	cfg, _ := config.Load()
	blobDir := blobDirFromConfig()
	lastPrune := time.Now()
	ing := ingest.NewIngester()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	drain := func() {
		if _, err := ing.Run(st, eventsPath, cfg); err != nil {
			_, _ = os.Stderr.WriteString("hxd: drain: " + err.Error() + "\n")
		}
	}

	// Poll loop: ingest only new spool lines, sleep; run retention every 10 min.
	// The spool lives on tmpfs, so drain once on shutdown to avoid losing the
	// last events written since the previous poll.
	tick := 3 * time.Second
	pruneInterval := 10 * time.Minute
	for {
		if _, err := ing.Run(st, eventsPath, cfg); err != nil {
			_, _ = os.Stderr.WriteString("hxd: ingest: " + err.Error() + "\n")
		}
		if time.Since(lastPrune) >= pruneInterval && cfg != nil {
			_, _ = retention.PruneEvents(dbc, cfg)
			_, _ = retention.PruneBlobs(dbc, blobDir, cfg)
			lastPrune = time.Now()
		}
		select {
		case <-sig:
			drain()
			return
		case <-time.After(tick):
		}
	}
}

func blobDirFromConfig() string {
	c, err := config.Load()
	if err == nil {
		return c.BlobDir
	}
	if v := os.Getenv("HX_BLOB_DIR"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "hx", "blobs")
}
