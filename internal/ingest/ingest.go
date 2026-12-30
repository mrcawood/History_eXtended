package ingest

import (
	"fmt"

	"github.com/mrcawood/History_eXtended/internal/config"
	"github.com/mrcawood/History_eXtended/internal/filter"
	"github.com/mrcawood/History_eXtended/internal/spool"
	"github.com/mrcawood/History_eXtended/internal/store"
)

type pair struct {
	pre  *store.PreEvent
	post *store.PostEvent
}

// Ingester tracks the spool read offset and pre events that have not yet seen
// their post event, so each poll handles only new lines.
type Ingester struct {
	Offset  int64
	pending map[string]*store.PreEvent
}

// NewIngester returns an Ingester positioned at offset zero.
func NewIngester() *Ingester {
	return &Ingester{pending: make(map[string]*store.PreEvent)}
}

func eventKey(sid string, seq int) string {
	return fmt.Sprintf("%s:%d", sid, seq)
}

// Run reads the full spool once. Kept for one-shot callers; the daemon uses an
// Ingester so repeated polls do not reprocess old events.
func Run(st *store.Store, eventsPath string, cfg *config.Config) (int, error) {
	return NewIngester().Run(st, eventsPath, cfg)
}

// Run reads new complete events from the spool, pairs pre+post events, and
// inserts them in one transaction. The offset advances only after commit, so a
// failed write is retried on the next poll without losing events.
// If cfg is non-nil, applies ignore_patterns and allowlist_mode before inserting.
func (i *Ingester) Run(st *store.Store, eventsPath string, cfg *config.Config) (int, error) {
	res, err := spool.ReadFrom(eventsPath, i.Offset)
	if err != nil {
		return 0, err
	}
	localPending := make(map[string]*store.PreEvent, len(i.pending))
	for k, v := range i.pending {
		localPending[k] = v
	}
	if res.Truncated {
		// Spool was rotated or cleared (for example tmpfs reset on boot).
		localPending = make(map[string]*store.PreEvent)
	}

	var pairs []pair
	for _, e := range res.Events {
		key := eventKey(e.Sid, e.Seq)
		if e.T == "pre" {
			localPending[key] = &store.PreEvent{
				T:    e.T,
				Ts:   e.Ts,
				Sid:  e.Sid,
				Seq:  e.Seq,
				Cmd:  e.Cmd,
				Cwd:  e.Cwd,
				Tty:  e.Tty,
				Host: e.Host,
			}
			continue
		}
		// post
		pre, ok := localPending[key]
		if !ok {
			continue
		}
		delete(localPending, key)
		if !filter.ShouldCapture(pre.Cmd, cfg) {
			continue
		}
		pairs = append(pairs, pair{
			pre: pre,
			post: &store.PostEvent{
				T:     e.T,
				Ts:    e.Ts,
				Sid:   e.Sid,
				Seq:   e.Seq,
				Exit:  e.Exit,
				DurMs: e.DurMs,
				Pipe:  e.Pipe,
			},
		})
	}

	inserted := 0
	if len(pairs) > 0 {
		tx, err := st.Begin()
		if err != nil {
			return 0, err
		}
		txSt := st.WithTx(tx)
		for _, p := range pairs {
			if err := txSt.EnsureSession(p.pre.Sid, p.pre.Host, p.pre.Tty, p.pre.Cwd, p.pre.Ts); err != nil {
				_ = tx.Rollback()
				return 0, err
			}
			cmdID, err := txSt.CmdID(p.pre.Cmd, p.pre.Ts)
			if err != nil {
				_ = tx.Rollback()
				return 0, err
			}
			insertedRow, err := txSt.InsertEvent(p.pre, p.post, cmdID)
			if err != nil {
				_ = tx.Rollback()
				return 0, err
			}
			if insertedRow {
				inserted++
			}
			if err := txSt.UpdateSessionEnded(p.pre.Sid, p.post.Ts); err != nil {
				_ = tx.Rollback()
				return 0, err
			}
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
	}

	i.pending = localPending
	i.Offset = res.NextOffset
	return inserted, nil
}
