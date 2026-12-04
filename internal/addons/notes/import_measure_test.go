package notes

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestMeasureImportLock measures what a large import costs the other
// writers of the server: a file database set as in production (WAL,
// _txlock=immediate, busy_timeout 5000), another connection writing every
// 50 ms. It runs only when ORRBY_NOTES_MEASURE names a folder for the
// databases (a few hundred MiB each, removed after each case):
//
//	ORRBY_NOTES_MEASURE=/some/folder go test ./internal/addons/notes -run TestMeasureImportLock -v -timeout 30m
func TestMeasureImportLock(t *testing.T) {
	dir := os.Getenv("ORRBY_NOTES_MEASURE")
	if dir == "" {
		t.Skip("set ORRBY_NOTES_MEASURE to a folder to measure")
	}
	cases := []struct {
		name    string
		size    int
		header  bool
		replace bool
		reader  bool // a read transaction open all along, as a long export
	}{
		{"20,000 notes of 12 KiB with id", 12 << 10, true, false, false},
		{"20,000 notes of 12 KiB with id, a long reader open", 12 << 10, true, false, true},
		{"20,000 notes of 1 KiB, replace of 20,000", 1 << 10, true, true, false},
		{"20,000 notes of 1 KiB, no header", 1 << 10, false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(dir, "measure.db")
			for _, p := range []string{path, path + "-wal", path + "-shm"} {
				_ = os.Remove(p) //nolint:gosec // G703: the folder the person running the measure named
			}
			defer func() {
				for _, p := range []string{path, path + "-wal", path + "-shm"} {
					_ = os.Remove(p) //nolint:gosec // G703: the folder the person running the measure named
				}
			}()
			dsn := "file:" + path + "?_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)" +
				"&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
			db, err := sql.Open("sqlite", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()
			migrate(t, db)
			e := envOn(t, db)
			const n = 20000
			if c.replace {
				if _, err := e.importDirect(alex, false, measureZip(t, n, c.size, true, "old")); err != nil {
					t.Fatal(err)
				}
				if err := indexAll(t.Context(), db); err != nil {
					t.Fatal(err)
				}
			}
			zipped := measureZip(t, n, c.size, c.header, "new")
			// The other writer checkpoints the WAL itself, as every
			// connection of the server: its wait holds the copy of the WAL
			// into the database that its commit may do, which the
			// checkpoint of the import and of the indexer keeps short.
			other, err := sql.Open("sqlite", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = other.Close() }()
			if _, err := other.ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS probe (x INTEGER)`); err != nil {
				t.Fatal(err)
			}
			if c.reader {
				reader, err := db.Conn(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = reader.Close() }()
				var n int
				if _, err := reader.ExecContext(t.Context(), `BEGIN DEFERRED`); err != nil {
					t.Fatal(err)
				}
				if err := reader.QueryRowContext(t.Context(), `SELECT count(*) FROM a_notes_notes`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				defer func() { _, _ = reader.ExecContext(context.Background(), `ROLLBACK`) }()
			}
			p := startProbe(other)
			start := time.Now()
			p.phase("import")
			if _, err := e.importDirect(alex, c.replace, zipped); err != nil {
				t.Fatal(err)
			}
			imported := time.Since(start)
			p.phase("index")
			batches, slow, longest := measureIndex(t, db)
			indexed := time.Since(start)
			t.Logf("%d batches, the longest %.2f s, %d over 1 s", batches, longest.Seconds(), slow)
			p.stop()
			if got := e.found(alex, "uniqnew19999"); len(got) != 1 {
				t.Errorf("the last note is not found: %v", got)
			}
			var wal int64
			if st, err := os.Stat(path + "-wal"); err == nil { //nolint:gosec // G703: the folder the person running the measure named
				wal = st.Size()
			}
			t.Logf("%s: import %.1f s, found after %.1f s, WAL at the end %d MiB; import: %s; index: %s",
				c.name, imported.Seconds(), indexed.Seconds(), wal>>20, p.report("import"), p.report("index"))
		})
	}
}

// measureZip is a zip of n notes of about size bytes of words, note i
// holding the word uniq<prefix><i>.
func measureZip(t *testing.T, n, size int, header bool, prefix string) []byte {
	t.Helper()
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: test data
	words := make([]string, 5000)
	for i := range words {
		var b strings.Builder
		for range 3 + r.IntN(7) {
			b.WriteByte("abcdefghijklmnopqrstuvwxyz"[r.IntN(26)])
		}
		words[i] = b.String()
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i := range n {
		w, err := zw.Create(fmt.Sprintf("%s%05d.md", prefix, i))
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if header {
			fmt.Fprintf(&b, "---\nid: \"%s%d\"\n---\n", prefix, i)
		}
		fmt.Fprintf(&b, "uniq%s%d", prefix, i)
		for b.Len() < size {
			b.WriteByte(' ')
			b.WriteString(words[r.IntN(len(words))])
		}
		if _, err := w.Write([]byte(b.String())); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// probe writes every 50 ms on its own connection and keeps, by phase, its
// longest wait and its failures.
type probe struct {
	mu      sync.Mutex
	current string
	longest map[string]time.Duration
	failed  map[string]int
	writes  map[string]int
	done    chan struct{}
	wg      sync.WaitGroup
}

func startProbe(db *sql.DB) *probe {
	p := &probe{longest: map[string]time.Duration{}, failed: map[string]int{}, writes: map[string]int{}, done: make(chan struct{})}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		for {
			select {
			case <-p.done:
				return
			case <-time.After(50 * time.Millisecond):
			}
			p.mu.Lock()
			phase := p.current
			p.mu.Unlock()
			t0 := time.Now()
			_, err := db.ExecContext(context.Background(), `INSERT INTO probe (x) VALUES (1)`)
			d := time.Since(t0)
			p.mu.Lock()
			p.writes[phase]++
			if err != nil {
				p.failed[phase]++
			}
			p.longest[phase] = max(p.longest[phase], d)
			p.mu.Unlock()
		}
	}()
	return p
}

func (p *probe) phase(name string) {
	p.mu.Lock()
	p.current = name
	p.mu.Unlock()
}

func (p *probe) stop() {
	close(p.done)
	p.wg.Wait()
}

func (p *probe) report(phase string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprintf("longest wait %.2f s, %d of %d writes failed", p.longest[phase].Seconds(), p.failed[phase], p.writes[phase])
}

// measureIndex runs the indexer as indexAll does, batch by batch, and
// returns the number of batches, of batches over 1 s, and the longest.
func measureIndex(t *testing.T, db *sql.DB) (batches, slow int, longest time.Duration) {
	t.Helper()
	for {
		t0 := time.Now()
		n, err := indexBatch(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return batches, slow, longest
		}
		d := time.Since(t0)
		batches++
		longest = max(longest, d)
		if d > time.Second {
			slow++
		}
		time.Sleep(indexPause)
	}
}
