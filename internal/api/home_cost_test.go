package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/storage"
)

// spyDB passes the store's queries to the database and notes the name of
// each (the "-- name:" line sqlc starts them with) and its first argument.
type spyDB struct {
	store.DBTX
	mu    sync.Mutex
	calls []spyCall
	// onQuery, when set, sees each query before it runs.
	onQuery func(query string, args []any)
}

type spyCall struct {
	Name string
	Arg  any
}

func queryName(query string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(query, "-- name: "), " ")
	return name
}

func (d *spyDB) note(query string, args []any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var arg any
	if len(args) > 0 {
		arg = args[0]
	}
	d.calls = append(d.calls, spyCall{Name: queryName(query), Arg: arg})
	if d.onQuery != nil {
		d.onQuery(query, args)
	}
}

func (d *spyDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	d.note(query, args)
	return d.DBTX.QueryContext(ctx, query, args...)
}

func (d *spyDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	d.note(query, args)
	return d.DBTX.QueryRowContext(ctx, query, args...)
}

// count is how many calls of query name were made with first argument arg.
func (d *spyDB) count(name string, arg any) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.calls {
		if c.Name == name && c.Arg == arg {
			n++
		}
	}
	return n
}

// recentWithSpy runs Recents for alex with the store watched.
func recentWithSpy(t *testing.T, f *filesTest, limit int) ([]recentJSON, *spyDB) {
	t.Helper()
	spy := &spyDB{DBTX: f.db}
	q := store.New(spy)
	p, err := personOf(t.Context(), q, f.alex)
	if err != nil {
		t.Fatal(err)
	}
	all, err := q.ListSpaces(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	saved := f.srv.q
	f.srv.q = q
	defer func() { f.srv.q = saved }()
	got, err := f.srv.recentFiles(t.Context(), p, all, limit)
	if err != nil {
		t.Fatal(err)
	}
	return got, spy
}

// A space whose root alex may not list is not read at all: no access
// entries, no candidates.
func TestHomeRecentSkipsClosedSpaces(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed'), (201, 'Board', 'managed'), (202, 'Box', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES
		(200, NULL, 'user', ?, 'read'), (202, NULL, 'user', ?, 'drop')`, f.alex.ID, f.alex.ID)
	for _, sp := range []int64{200, 201, 202} {
		f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at) VALUES (?, ?, 'f.txt', 0, 10)`, fmt.Sprintf("f%d", sp-200), sp)
	}
	// Board: a file alex reads, below a root he has nothing on.
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (201, 'f1', 'user', ?, 'read')`, f.alex.ID)

	got, spy := recentWithSpy(t, f, 8)
	if names := recentNames(got); names != "f.txt" || got[0].SpaceID != 200 {
		t.Errorf("recent = %s, want Team's f.txt only", names)
	}
	for _, sp := range []int64{201, 202} {
		if n := spy.count("ListRecentFiles", sp) + spy.count("ListSpaceACL", sp); n != 0 {
			t.Errorf("space %d read %d times, want 0", sp, n)
		}
	}
	if spy.count("ListRecentFiles", int64(200)) != 1 {
		t.Errorf("Team read %d times, want 1", spy.count("ListRecentFiles", int64(200)))
	}
}

// A space stops being read once it has limit files, and after recentScanMax
// candidates whatever it found.
func TestHomeRecentScanBounds(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	// 300 files alex reads.
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 300)
		INSERT INTO nodes (id, space_id, name, is_dir, updated_at) SELECT 'v' || i, 200, 'v' || i, 0, 100 + i FROM n`)
	got, spy := recentWithSpy(t, f, 3)
	if names := recentNames(got); names != "v300,v299,v298" {
		t.Errorf("recent = %s", names)
	}
	if n := spy.count("ListRecentFiles", int64(200)); n != 1 {
		t.Errorf("%d pages read for 3 files, want 1", n)
	}

	// recentScanMax files hidden from alex, newer than one he reads.
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE space_id = 200`)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO nodes (id, space_id, name, is_dir, updated_at, hidden_without_access, inherit_acl)
		SELECT 'h' || i, 200, 'h' || i, 0, 1000 + i, 1, 0 FROM n`, recentScanMax)
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at) VALUES ('old', 200, 'old.txt', 0, 50)`)
	got, spy = recentWithSpy(t, f, 8)
	if len(got) != 0 {
		t.Errorf("past the scan bound: recent = %s, want none", recentNames(got))
	}
	if n, want := spy.count("ListRecentFiles", int64(200)), recentScanMax/recentPage; n != want {
		t.Errorf("%d pages read, want %d", n, want)
	}
	// One hidden file fewer: the old one is the last candidate judged.
	f.exec(`UPDATE nodes SET deleted_at = 1 WHERE id = 'h1'`)
	got, _ = recentWithSpy(t, f, 8)
	if names := recentNames(got); names != "old.txt" {
		t.Errorf("at the scan bound: recent = %s, want old.txt", names)
	}
}

// Two files with one date split across two pages: both come, once.
func TestHomeRecentCursorTies(t *testing.T) {
	f := newFilesTest(t)
	f.exec(`INSERT INTO spaces (id, name, type) VALUES (200, 'Team', 'managed')`)
	f.exec(`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level) VALUES (200, NULL, 'user', ?, 'read')`, f.alex.ID)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO nodes (id, space_id, name, is_dir, updated_at, hidden_without_access, inherit_acl)
		SELECT 'h' || i, 200, 'h' || i, 0, 1000 + i, 1, 0 FROM n`, recentPage-1)
	// The 100th and 101st candidates, and an older one.
	f.exec(`INSERT INTO nodes (id, space_id, name, is_dir, updated_at) VALUES
		('tb', 200, 'b.txt', 0, 50), ('ta', 200, 'a.txt', 0, 50), ('t0', 200, 'z.txt', 0, 40)`)
	got, spy := recentWithSpy(t, f, 8)
	if names := recentNames(got); names != "b.txt,a.txt,z.txt" {
		t.Errorf("recent = %s, want b.txt,a.txt,z.txt", names)
	}
	if n := spy.count("ListRecentFiles", int64(200)); n != 2 {
		t.Errorf("%d pages read, want 2", n)
	}
}

func TestHomeMemo(t *testing.T) {
	var m homeMemo
	t0 := time.Unix(1000, 0)
	calls := 0
	compute := func() (homeResponse, error) {
		calls++
		return homeResponse{Audience: fmt.Sprint("n", calls)}, nil
	}
	alex8, alex3, other8 := homeKey{user: 1, limit: 8}, homeKey{user: 1, limit: 3}, homeKey{user: 2, limit: 8}
	got, _ := m.get(t0, alex8, compute)
	if again, _ := m.get(t0.Add(homeMemoTTL-time.Millisecond), alex8, compute); again.Audience != got.Audience || calls != 1 {
		t.Errorf("within the memo's time: %d computations, want 1", calls)
	}
	if _, _ = m.get(t0, alex3, compute); calls != 2 {
		t.Errorf("another limit shares the answer")
	}
	if _, _ = m.get(t0, other8, compute); calls != 3 {
		t.Errorf("another user shares the answer")
	}
	if _, _ = m.get(t0.Add(homeMemoTTL), alex8, compute); calls != 4 {
		t.Errorf("past the memo's time: the old answer")
	}
	if _, _ = m.get(t0.Add(-time.Second), alex8, compute); calls != 5 {
		t.Errorf("clock set back: the old answer")
	}

	// An error goes to the caller, and is not kept.
	boom := errors.New("boom")
	if _, err := m.get(t0, homeKey{user: 9}, func() (homeResponse, error) { return homeResponse{}, boom }); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
	if _, err := m.get(t0, homeKey{user: 9}, compute); err != nil || calls != 6 {
		t.Errorf("an error was kept: %v, %d computations", err, calls)
	}

	// Concurrent callers wait for the computation under way.
	var running atomic.Int32
	release := make(chan struct{})
	slow := func() (homeResponse, error) {
		running.Add(1)
		<-release
		return homeResponse{Audience: "slow"}, nil
	}
	var wg sync.WaitGroup
	results := make([]string, 8)
	first := make(chan struct{})
	wg.Go(func() {
		close(first)
		r, _ := m.get(t0, homeKey{user: 7}, slow)
		results[0] = r.Audience
	})
	<-first
	for running.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	for i := 1; i < len(results); i++ {
		wg.Go(func() {
			r, _ := m.get(t0, homeKey{user: 7}, slow)
			results[i] = r.Audience
		})
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	if running.Load() != 1 {
		t.Errorf("%d computations for concurrent callers, want 1", running.Load())
	}
	for i, r := range results {
		if r != "slow" {
			t.Errorf("caller %d got %q", i, r)
		}
	}

	// Past homeMemoMax keys, the stale answers go.
	var big homeMemo
	for i := range homeMemoMax {
		_, _ = big.get(t0, homeKey{user: int64(i)}, compute)
	}
	_, _ = big.get(t0.Add(homeMemoTTL), homeKey{user: -1}, compute)
	if len(big.m) != 1 {
		t.Errorf("%d answers kept, want 1", len(big.m))
	}
}

// The route answers from the memo for homeMemoTTL.
func TestHomeRouteMemo(t *testing.T) {
	f := newFilesTest(t)
	now := time.Now()
	f.srv.now = func() time.Time { return now }
	f.addFile("a", f.alexSpace, "", "a.txt", "a")
	if names := recentNames(decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC))).Recent); names != "a.txt" {
		t.Fatalf("recent = %s", names)
	}
	f.addFile("b", f.alexSpace, "", "b.txt", "b")
	f.exec(`UPDATE nodes SET updated_at = updated_at + 10 WHERE id = 'b'`)
	if names := recentNames(decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC))).Recent); names != "a.txt" {
		t.Errorf("within the memo's time: recent = %s, want a.txt", names)
	}
	now = now.Add(homeMemoTTL)
	if names := recentNames(decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home", nil, withCookie(f.alexC))).Recent); names != "b.txt,a.txt" {
		t.Errorf("after it: recent = %s, want b.txt,a.txt", names)
	}
}

func TestRoundDisk(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		total, free uint64
		want        diskJSON
	}{
		{10*gib + 600*mib, 4*gib + 1000*mib, diskJSON{TotalBytes: 11 * gib, FreeBytes: 4 * gib}},
		{10*gib + 400*mib, 500 * mib, diskJSON{TotalBytes: 10 * gib, FreeBytes: 0}},
		{10*gib + 512*mib, 10*gib - 1, diskJSON{TotalBytes: 11 * gib, FreeBytes: 9 * gib}},
		{gib/2 - 1, 0, diskJSON{}},
		{math.MaxUint64, math.MaxUint64, diskJSON{TotalBytes: math.MaxInt64, FreeBytes: math.MaxInt64 / gib * gib}},
	} {
		if got := roundDisk(c.total, c.free); got != c.want {
			t.Errorf("roundDisk(%d, %d) = %+v, want %+v", c.total, c.free, got, c.want)
		}
	}
}

// Every user sees the disk rounded; nobody sees it on S3.
func TestHomeDisk(t *testing.T) {
	f := newFilesTest(t)
	f.srv.diskStats = func(string) (uint64, uint64, error) { return 100*gib + 7, 30*gib + 12345, nil }
	if f.srv.dataDir == "" {
		f.srv.dataDir = t.TempDir()
	}
	for _, c := range []*http.Cookie{f.alexC, f.adminC} {
		got := decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=0", nil, withCookie(c)))
		if got.Disk == nil || *got.Disk != (diskJSON{TotalBytes: 100 * gib, FreeBytes: 30 * gib}) {
			t.Errorf("disk = %+v", got.Disk)
		}
	}
	f.exec(`INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`,
		storage.SettingKind, storage.KindS3)
	got := decodeAs[homeBody](t, f.do(http.MethodGet, "/api/v1/home?recent=1", nil, withCookie(f.alexC)))
	if got.Disk != nil {
		t.Errorf("disk on S3 = %+v, want null", got.Disk)
	}
}
