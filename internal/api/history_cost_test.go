package api

// The cost of the caps of the history purge on 1 million old versions
// (review of PR #215): the room of a space is read once per purge, never
// again inside each write transaction of 500.

import (
	"context"
	"slices"
	"testing"
	"time"
)

// fillVersions inserts n old versions of 1,000 bytes in the space sp.
func (e *keepEnv) fillVersions(sp int64, n int) {
	e.t.Helper()
	e.exec(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x < ?)
		INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at)
		SELECT printf('k%07d', x), printf('n%d', x % 1000), ?, 1000, ? + x FROM c`, n, sp, e.clock.Unix()-int64(n))
}

// TestHistoryQuotaCapCostPerChunk: on 1 million old versions, a quota cap
// of 5 chunks costs about one read of the room, not one per chunk.
func TestHistoryQuotaCapCostPerChunk(t *testing.T) {
	if testing.Short() {
		t.Skip("1 million rows")
	}
	e := newKeepEnv(t)
	ctx := t.Context()
	const n = 1000000
	e.fillVersions(e.adminSpace(), n)
	t0 := time.Now()
	if _, err := e.srv.q.HistoryUsage(ctx); err != nil {
		t.Fatal(err)
	}
	usage := time.Since(t0)
	t0 = time.Now()
	if _, err := e.srv.q.HistoryUnquotedSpacesBySize(ctx); err != nil {
		t.Fatal(err)
	}
	bySize := time.Since(t0)
	e.exec(`UPDATE users SET quota_bytes = ? WHERE username = 'admin'`, 2*1000*(n-2500)) // 5 chunks
	t0 = time.Now()
	if err := e.srv.History().Purge(ctx); err != nil {
		t.Fatal(err)
	}
	purge := time.Since(t0)
	if left := e.count(`SELECT count(*) FROM history_blobs`); left != n-2500 {
		t.Errorf("%d old versions left, want %d", left, n-2500)
	}
	t.Logf("HistoryUsage %s, HistoryUnquotedSpacesBySize %s, Purge (5 chunks) %s", usage, bySize, purge)
	if budget := 3*usage + 2*bySize + 500*time.Millisecond; purge > budget {
		t.Errorf("Purge of 5 chunks took %s, over %s: the room is read again inside each chunk", purge, budget)
	}
}

// TestHistoryQuotaCapDoesNotStallWriters: a quota lowered far on 1 million
// old versions (20 chunks): a writer is never held for a good part of the
// purge, and keeps writing between the chunks.
//
// The measure does not depend on the speed of the machine (#315: a fixed
// limit of one second failed on a loaded CT, where the writer waited 1.07 s).
// A purge made of chunks holds the database one chunk at a time, about a
// twentieth of its duration. So a writer is stalled when its longest wait is
// over an eighth of the purge itself (measured in the same run, so a loaded
// machine slows both), or when it could write only a few times meanwhile. A
// purge that kept a transaction open, or was cut in a few big chunks, holds
// the writer for a large part of its duration.
func TestHistoryQuotaCapDoesNotStallWriters(t *testing.T) {
	if testing.Short() {
		t.Skip("1 million rows")
	}
	e := newKeepEnv(t)
	ctx := t.Context()
	const n = 1000000
	e.fillVersions(e.adminSpace(), n)
	e.exec(`UPDATE users SET quota_bytes = ? WHERE username = 'admin'`, 2*1000*(n-10000)) // 20 chunks
	stop := make(chan struct{})
	type res struct {
		waits []time.Duration
		errs  int
	}
	out := make(chan res, 1)
	go func() {
		var r res
		for runs := 0; ; runs++ {
			select {
			case <-stop:
				out <- r
				return
			default:
			}
			t0 := time.Now()
			_, err := e.db.ExecContext(context.Background(), `UPDATE users SET last_login_at = ? WHERE username = 'admin'`, runs)
			r.waits = append(r.waits, time.Since(t0))
			if err != nil {
				r.errs++
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	t0 := time.Now()
	if err := e.srv.History().Purge(ctx); err != nil {
		t.Fatal(err)
	}
	took := time.Since(t0)
	close(stop)
	r := <-out
	longest := slices.Max(r.waits)
	sorted := slices.Sorted(slices.Values(r.waits))
	p99 := sorted[len(sorted)*99/100]
	t.Logf("Purge of 20 chunks on %d versions: %s; writer: %d writes, longest wait %s (%.1f%% of the purge), 99th percentile %s, %d errors",
		n, took, len(r.waits), longest, 100*float64(longest)/float64(took), p99, r.errs)
	if r.errs > 0 {
		t.Errorf("%d writes failed during the quota cap", r.errs)
	}
	if longest > took/8 {
		t.Errorf("a writer waited %s during a purge of %s: the database was held for over an eighth of it", longest, took)
	}
	if len(r.waits) < 10 {
		t.Errorf("a writer could write only %d times during a purge of %s", len(r.waits), took)
	}
}
