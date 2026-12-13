package storagemove

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/quelquun667/orrby/internal/storage"
)

// The measures of the contract, run only with ORRBY_MOVE_MEASURE=1:
//
//	ORRBY_MOVE_MEASURE=1 go test ./internal/storagemove/ -run 'TestMeasure' -count=1 -v -timeout 1200s
//
// (with ORRBY_TEST_S3_* for the copy to S3; ORRBY_MOVE_MEASURE_N sets the
// size of the big database, 1 000 000 nodes by default).

func measureOnly(t *testing.T) {
	t.Helper()
	if os.Getenv("ORRBY_MOVE_MEASURE") == "" {
		t.Skip("ORRBY_MOVE_MEASURE is not set")
	}
}

// peakHeap samples the heap in use until stop is closed.
func peakHeap(stop <-chan struct{}) <-chan uint64 {
	out := make(chan uint64, 1)
	go func() {
		var peak uint64
		var ms runtime.MemStats
		tk := time.NewTicker(20 * time.Millisecond)
		defer tk.Stop()
		for {
			runtime.ReadMemStats(&ms)
			peak = max(peak, ms.HeapInuse)
			select {
			case <-stop:
				out <- peak
				return
			case <-tk.C:
			}
		}
	}()
	return out
}

func measureCopy(t *testing.T, v *env, start func()) {
	t.Helper()
	const size = 500 << 20
	key := uuid.NewString()
	h := sha256.New()
	body := io.TeeReader(io.LimitReader(rand.NewChaCha8([32]byte{1}), size), h)
	if _, err := v.src.Put(v.ctx, key, body); err != nil {
		t.Fatal(err)
	}
	v.exec(`INSERT INTO nodes (id, space_id, name, is_dir, size, object_key, sha256) VALUES (?, 1, 'big', 0, ?, ?, ?)`,
		uuid.NewString(), size, key, hex.EncodeToString(h.Sum(nil)))
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base := ms.HeapInuse
	stop := make(chan struct{})
	peak := peakHeap(stop)
	t0 := time.Now()
	start()
	v.run(in(Switched))
	took := time.Since(t0)
	close(stop)
	t.Logf("measured: copy of 500 MiB in %v; heap in use %d MiB at rest, %d MiB at the peak",
		took.Round(time.Millisecond), base>>20, (<-peak)>>20)
}

// TestMeasureCopyMemory: the memory of the copy of one object of 500 MiB.
func TestMeasureCopyMemory(t *testing.T) {
	measureOnly(t)
	t.Run("local", func(t *testing.T) {
		v := newEnv(t, nil, storage.Status{})
		measureCopy(t, v, func() { v.start() })
	})
	t.Run("s3", func(t *testing.T) {
		m := minioFor(t)
		v := newEnv(t, nil, storage.Status{})
		dst := m.loc(m.bucket(t), "orrby/")
		measureCopy(t, v, func() { m.startS3(t, v, dst) })
	})
}

// TestMeasureCatchUpAndFreeze: a catch-up pass over a big database where
// everything is copied, then the freeze with no write running.
func TestMeasureCatchUpAndFreeze(t *testing.T) {
	measureOnly(t)
	n := 1_000_000
	if s := os.Getenv("ORRBY_MOVE_MEASURE_N"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	v := newEnv(t, nil, storage.Status{})
	v.e.t.lastPass = 30 * time.Second
	t0 := time.Now()
	v.exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
SELECT printf('n%d', i), 1, printf('f%d', i), 0, 10, printf('%08x-0000-4000-8000-%012x', i, i) FROM c`, n)
	m := v.start()
	v.exec(`INSERT INTO storage_move_keys (move_id, object_key, size) SELECT ?, object_key, size FROM nodes WHERE object_key IS NOT NULL`, m.ID)
	t.Logf("%d nodes and keys written in %v", n, time.Since(t0).Round(time.Millisecond))
	r := &run{move: m.ID, target: v.target(), absent: map[string]bool{}, verifyBad: map[string]int{}}
	for i := range 2 {
		t1 := time.Now()
		res, err := v.e.pass(v.ctx, r, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("measured: catch-up pass %d over %d nodes, nothing to copy: %v (%+v)", i+1, n, time.Since(t1).Round(time.Millisecond), res)
	}

	v.exec(`UPDATE storage_move SET state = 'catching_up' WHERE id = ?`, m.ID)
	var closed time.Time
	var through atomic.Int64
	var once sync.Once
	v.e.hooks.beforeFreeze = func() { closed = time.Now() }
	v.e.hooks.lastPassQuery = func(string) error {
		once.Do(func() {
			go func() {
				_, release, err := v.h.holder.BeginWrite(context.Background())
				if err == nil {
					release()
				}
				through.Store(time.Now().UnixNano())
			}()
		})
		return nil
	}
	miss := 0
	t2 := time.Now()
	out := v.e.freeze(v.ctx, r, &miss)
	took := time.Since(t2)
	for i := 0; through.Load() == 0 && i < 10000; i++ {
		time.Sleep(time.Millisecond)
	}
	gate := time.Duration(through.Load() - closed.UnixNano())
	t.Logf("measured: freeze over %d keys, no write running: writes held %v (from the freeze to the first write let through); freeze() took %v, outcome %v, state %s",
		n, gate.Round(time.Millisecond), took.Round(time.Millisecond), out, v.move().State)
}

// TestMeasureTotals: StorageMoveTotals, each key once, on ORRBY_MOVE_MEASURE_N
// nodes (1 million by default), each also named by an event, plus a version
// for one node in five and a thumbnail for one in ten; and the former sum
// of counts beside it.
func TestMeasureTotals(t *testing.T) {
	measureOnly(t)
	n := 1_000_000
	if s := os.Getenv("ORRBY_MOVE_MEASURE_N"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	v := newEnv(t, nil, storage.Status{})
	v.exec(`WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM c WHERE i < ?)
INSERT INTO nodes (id, space_id, name, is_dir, size, object_key)
SELECT printf('n%d', i), 1, printf('f%d', i), 0, 10, printf('%08x-0000-4000-8000-%012x', i, i) FROM c`, n)
	v.exec(`INSERT INTO node_events (node_id, space_id, type, object_key, size) SELECT id, 1, 'create', object_key, size FROM nodes`)
	v.exec(`INSERT INTO history_blobs (object_key, node_id, space_id, size, released_at)
SELECT printf('%08x-0000-4000-9000-%012x', rowid, rowid), id, 1, 10, 0 FROM nodes WHERE rowid % 5 = 0`)
	v.exec(`INSERT INTO thumbnails (node_id, size, object_key)
SELECT id, 256, printf('thumbs/%08x-0000-4000-a000-%012x', rowid, rowid) FROM nodes WHERE rowid % 10 = 0`)
	t0 := time.Now()
	tot, err := v.h.q.StorageMoveTotals(v.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("measured: StorageMoveTotals over %d nodes: %v (%+v)", n, time.Since(t0).Round(time.Millisecond), tot)
	t1 := time.Now()
	var former int64
	if err := v.h.db.QueryRowContext(v.ctx, `SELECT
  (SELECT count(*) FROM nodes WHERE object_key IS NOT NULL)
  + (SELECT count(*) FROM thumbnails WHERE object_key NOT LIKE 'mthumbs/%')
  + (SELECT count(DISTINCT object_key) FROM node_events WHERE object_key IS NOT NULL)
  + (SELECT count(*) FROM history_blobs) + (SELECT count(*) FROM addon_blobs)`).Scan(&former); err != nil {
		t.Fatal(err)
	}
	t.Logf("measured: the former sum of counts: %v (%d objects)", time.Since(t1).Round(time.Millisecond), former)
}
