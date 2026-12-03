package history

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestRestoreMeasure times the restore of a folder of 10,000 files in a
// space of 109,001 nodes: 5,000 renamed and 5,000 given a new content
// since the date restored, so 10,000 changes. It prints the dry run, the
// restore, the longest write transaction it held, and what a concurrent
// writer (a rename every 50 ms, as a person working in another folder)
// waited. It runs only with ORRBY_HISTORY_MEASURE=1.
func TestRestoreMeasure(t *testing.T) {
	if os.Getenv("ORRBY_HISTORY_MEASURE") != "1" {
		t.Skip("set ORRBY_HISTORY_MEASURE=1")
	}
	f := newFixture(t)
	writable(f)
	big := "10000000-0000-4000-8000-000000000000"
	start := time.Now()
	f.gesture(1100,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, created_at, updated_at) VALUES ('`+big+`', 5, NULL, 'Big', 1, 1100, 1100)`,
		`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 999)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT printf('20000000-0000-4000-8000-%012d', i), 5, NULL, printf('D%04d', i), 1 FROM s`,
		`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 9999)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key, created_at, updated_at)
		 SELECT printf('30000000-0000-4000-8000-%012d', i), 5, '`+big+`', printf('f%05d.txt', i), 0, 10, 'text/plain', printf('kb%d', i), 1100, 1100 FROM s`,
		`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 98999)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key)
		 SELECT printf('40000000-0000-4000-8000-%012d', i), 5, printf('20000000-0000-4000-8000-%012d', i / 99),
		        printf('g%05d.txt', i), 0, 10, 'text/plain', printf('kg%d', i) FROM s`)
	f.gesture(1200, `UPDATE nodes SET name = 'r' || name WHERE parent_id = '`+big+`' AND CAST(substr(name, 2, 5) AS INTEGER) % 2 = 0`)
	f.gesture(1300, `UPDATE nodes SET object_key = 'n' || object_key, size = 20, updated_at = 1300
		WHERE parent_id = '`+big+`' AND CAST(substr(name, 2, 5) AS INTEGER) % 2 = 1`)
	f.exec(`ANALYZE`)
	t.Logf("fill: %v", time.Since(start))
	var mu sync.Mutex
	var longest time.Duration
	txs := 0
	restoreTxDone = func(d time.Duration) {
		mu.Lock()
		defer mu.Unlock()
		longest = max(longest, d)
		txs++
	}
	t.Cleanup(func() { restoreTxDone = nil })
	s := time.Now()
	dry, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: big, At: at(1150), DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	dryTime := time.Since(s)

	// The concurrent writer renames a file of another folder every 50 ms
	// while the restore runs.
	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	var waitMax time.Duration
	writes, failed := 0, 0
	wg.Go(func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			w := time.Now()
			_, err := f.db.ExecContext(context.WithoutCancel(ctx),
				`UPDATE nodes SET name = ? WHERE id = '40000000-0000-4000-8000-000000000000'`, fmt.Sprintf("w%d.txt", i))
			waitMax = max(waitMax, time.Since(w))
			writes++
			if err != nil {
				failed++
				t.Logf("concurrent rename %d: %v", i, err)
			}
		}
	})
	s = time.Now()
	res, err := f.r.Restore(t.Context(), samID, addon.RestoreRequest{NodeID: big, At: at(1150), Expect: dry.Plan.Fingerprint})
	total := time.Since(s)
	stop()
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan %s; dry run %v; restore %v in %d write transactions, the longest %v; remaining %d",
		counts(dry.Plan), dryTime, total, txs, longest, res.Remaining)
	t.Logf("concurrent writer: %d renames, %d failed, longest wait %v", writes, failed, waitMax)
	if dry.Plan.Moved != 5000 || dry.Plan.Changed != 5000 || res.Remaining != 0 {
		t.Errorf("plan %s, remaining %d", counts(dry.Plan), res.Remaining)
	}
	if failed > 0 || waitMax > time.Second {
		t.Errorf("the concurrent writer waited %v, %d failed", waitMax, failed)
	}
}
