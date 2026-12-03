package history

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

// TestReaderMeasure times the reading on a large space: a folder of 10,000
// files and 1,000 folders of 99 files (109,001 nodes), a baseline, then
// 200,000 changes drawn at random over 31 days. It runs only with
// ORRBY_HISTORY_MEASURE=1 and prints the 95th percentile of each call.
func TestReaderMeasure(t *testing.T) {
	if os.Getenv("ORRBY_HISTORY_MEASURE") != "1" {
		t.Skip("set ORRBY_HISTORY_MEASURE=1")
	}
	f := newFixture(t)
	const day = 86400
	big := "10000000-0000-4000-8000-000000000000"
	start := time.Now()
	f.exec(
		`DELETE FROM history_spaces WHERE space_id = 5`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir) VALUES ('`+big+`', 5, NULL, 'Big', 1)`,
		`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 999)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir) SELECT printf('20000000-0000-4000-8000-%012d', i), 5, NULL, printf('D%04d', i), 1 FROM s`,
		`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 9999)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key)
		 SELECT printf('30000000-0000-4000-8000-%012d', i), 5, '`+big+`', printf('f%05d.txt', i), 0, 10, 'text/plain', printf('kb%d', i) FROM s`,
		`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 98999)
		 INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key)
		 SELECT printf('40000000-0000-4000-8000-%012d', i), 5, printf('20000000-0000-4000-8000-%012d', i / 99),
		        printf('g%05d.txt', i), 0, 10, 'text/plain', printf('kg%d', i) FROM s`,
		`INSERT INTO node_history (node_id, space_id, at, kind, parent_id, name, is_dir, size, mime, object_key, sha256,
		                          created_at, modified_at, trashed, narrowed)
		 SELECT id, space_id, 1000, 'baseline', parent_id, name, is_dir, size, mime, object_key, sha256, 1000, 1000, 0, 0
		 FROM nodes WHERE space_id = 5`,
		fmt.Sprintf(`WITH RECURSIVE s(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM s WHERE i < 199999),
		 pick AS MATERIALIZED (SELECT i, abs(random()) %% 109000 AS n, 1001 + abs(random()) %% (31 * %d) AS at FROM s)
		 INSERT INTO node_history (node_id, space_id, at, kind, parent_id, name, is_dir, size, mime, object_key,
		                          created_at, modified_at, trashed, narrowed)
		 SELECT CASE WHEN n < 10000 THEN printf('30000000-0000-4000-8000-%%012d', n) ELSE printf('40000000-0000-4000-8000-%%012d', n - 10000) END,
		        5, at, 'content',
		        CASE WHEN n < 10000 THEN '`+big+`' ELSE printf('20000000-0000-4000-8000-%%012d', (n - 10000) / 99) END,
		        printf('c%%d.txt', n), 0, 10, 'text/plain', printf('kc%%d', i), 1000, at, 0, 0
		 FROM pick ORDER BY at`, day),
		`INSERT INTO history_spaces (space_id, recording, floor_at) VALUES (5, 1, 1000)`,
		`ANALYZE`,
	)
	t.Logf("fill: %v", time.Since(start))
	f.r.now = func() time.Time { return time.Unix(1000+32*day, 0) }
	ctx := t.Context()
	p95 := func(name string, fn func() error) {
		var d []time.Duration
		for range 20 {
			s := time.Now()
			if err := fn(); err != nil {
				t.Fatal(err)
			}
			d = append(d, time.Since(s))
		}
		slices.Sort(d)
		t.Logf("%s: p95 %v (median %v)", name, d[18], d[10])
	}
	mid := time.Unix(1000+15*day, 0)
	p95("folder of 10,000, day 15", func() error {
		got, err := f.r.Children(ctx, samID, 5, big, mid)
		if err == nil && len(got.Items) != 10000 {
			err = fmt.Errorf("%d items", len(got.Items))
		}
		return err
	})
	p95("folder of 10,000, day 1", func() error {
		_, err := f.r.Children(ctx, samID, 5, big, time.Unix(1000+day, 0))
		return err
	})
	p95("root of the 109,001-node space (1,001 items), day 15", func() error {
		_, err := f.r.Children(ctx, samID, 5, "", mid)
		return err
	})
	p95("folder of 99, day 15", func() error {
		_, err := f.r.Children(ctx, samID, 5, "20000000-0000-4000-8000-000000000500", mid)
		return err
	})
	p95("activity of the folder of 10,000 (31 days, limit 10,000)", func() error {
		_, err := f.r.Activity(ctx, samID, 5, big, time.Time{}, time.Time{}, 10000)
		return err
	})
	p95("activity of a folder of 99", func() error {
		_, err := f.r.Activity(ctx, samID, 5, "20000000-0000-4000-8000-000000000500", time.Time{}, time.Time{}, 10000)
		return err
	})
	p95("versions of a file", func() error {
		_, err := f.r.Versions(ctx, samID, "30000000-0000-4000-8000-000000000042")
		return err
	})
}
