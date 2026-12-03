package space

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sqlite "modernc.org/sqlite"
)

// countConnector opens the database with modernc's driver and counts the
// statements SQLite compiles, by query. Its connections hide the driver's
// ExecContext and QueryContext, so database/sql prepares every statement
// through PrepareContext, which counts it.
type countConnector struct {
	dsn  string
	mu   sync.Mutex
	n    map[string]int // compiled
	runs map[string]int // run
}

func (c *countConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := (&sqlite.Driver{}).Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &countConn{Conn: conn, c: c}, nil
}

func (c *countConnector) Driver() driver.Driver { return &sqlite.Driver{} }

func (c *countConnector) reset() {
	c.mu.Lock()
	c.n, c.runs = map[string]int{}, map[string]int{}
	c.mu.Unlock()
}

// most returns the query compiled the most times, and how many.
func (c *countConnector) most() (string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var q string
	var n int
	for k, v := range c.n {
		if v > n {
			q, n = k, v
		}
	}
	return q, n
}

// of counts the compilations (or the runs) of the queries with that prefix.
func (c *countConnector) of(prefix string, runs bool) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.n
	if runs {
		m = c.runs
	}
	n := 0
	for k, v := range m {
		if strings.HasPrefix(k, prefix) {
			n += v
		}
	}
	return n
}

type countConn struct {
	driver.Conn // Prepare, Close, Begin only
	c           *countConnector
}

func (cc *countConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	cc.c.mu.Lock()
	cc.c.n[query]++
	cc.c.mu.Unlock()
	st, err := cc.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &countStmt{Stmt: st, c: cc.c, query: query}, nil
}

// countStmt counts the runs of a statement.
type countStmt struct {
	driver.Stmt
	c     *countConnector
	query string
}

func (s *countStmt) ran() {
	s.c.mu.Lock()
	s.c.runs[s.query]++
	s.c.mu.Unlock()
}

func (s *countStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	s.ran()
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
}

func (s *countStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	s.ran()
	return s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
}

func (cc *countConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return cc.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
}

// TestScanPreparesEachStatementOncePerFolder: a scan compiles each
// statement at most a few times per folder, never once per item (issue
// #147): a statement that writes nodes is compiled with all the triggers on
// nodes, which cost more than the write. And a first scan adds a folder's
// items with one statement. First scan (items added), a scan after every
// file changed, a scan after a folder's files went away.
func TestScanPreparesEachStatementOncePerFolder(t *testing.T) {
	f := newMountFixture(t)
	var file string
	if err := f.db.QueryRowContext(f.ctx, `SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	cc := &countConnector{dsn: "file:" + file + "?_txlock=immediate&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)"}
	cc.reset()
	counted := sql.OpenDB(cc)
	t.Cleanup(func() { _ = counted.Close() })
	f.idx = NewStoreIndex(counted, f.spaceID)
	f.sc = NewScanner(f.sp, f.idx)

	const dirs, perDir = 3, 40
	for d := range dirs {
		dir := filepath.Join(f.root, fmt.Sprintf("d%d", d))
		if err := os.Mkdir(dir, 0o750); err != nil {
			t.Fatal(err)
		}
		for i := range perDir {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d.txt", i)), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The folders scanned, the root's included; a statement compiled more
	// often than twice per folder runs per item.
	limit := 2 * (dirs + 1)
	scan := func(what string, want int64) {
		t.Helper()
		cc.reset()
		if err := f.sc.Run(f.ctx); err != nil {
			t.Fatal(err)
		}
		if q, n := cc.most(); n > limit {
			t.Errorf("%s: a statement was compiled %d times for %d folders, want at most %d:\n%s", what, n, dirs+1, limit, q)
		}
		got, err := f.q.MountIndexCount(f.ctx, f.spaceID)
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: indexed %d items, want %d", what, got, want)
		}
	}

	scan("first scan", dirs*perDir+dirs)
	// The items of a folder are added with one statement: each one that
	// writes nodes opens a statement journal and makes the name index
	// write out what it holds.
	if n := cc.of("-- name: MountIndexPut", true); n < 1 || n > dirs+1 {
		t.Errorf("first scan: %d statements added the items of %d folders, want 1 to %d (one per folder)", n, dirs+1, dirs+1)
	}

	later := time.Now().Add(time.Hour)
	for d := range dirs {
		for i := range perDir {
			p := filepath.Join(f.root, fmt.Sprintf("d%d", d), fmt.Sprintf("f%02d.txt", i))
			if err := os.Chtimes(p, later, later); err != nil {
				t.Fatal(err)
			}
		}
	}
	scan("every file changed", dirs*perDir+dirs)
	if n := cc.of("-- name: MountIndexUpdate ", false); n < 1 {
		t.Error("every file changed: MountIndexUpdate never compiled, want the changes written")
	}
	var changed int64
	if err := f.db.QueryRowContext(f.ctx, `SELECT count(*) FROM nodes WHERE space_id = ? AND is_dir = 0 AND fs_mtime_ns = ?`,
		f.spaceID, later.UnixNano()).Scan(&changed); err != nil {
		t.Fatal(err)
	}
	if changed != dirs*perDir {
		t.Errorf("every file changed: %d files have the new date, want %d", changed, dirs*perDir)
	}

	for i := range perDir {
		if err := os.Remove(filepath.Join(f.root, "d0", fmt.Sprintf("f%02d.txt", i))); err != nil {
			t.Fatal(err)
		}
	}
	scan("a folder emptied", (dirs-1)*perDir+dirs)
	if n := cc.of("-- name: MountIndexForget ", false); n < 1 {
		t.Error("a folder emptied: MountIndexForget never compiled, want the items removed")
	}
}
