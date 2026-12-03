package db

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// A copy is reused only while its boot counter equals the live one: a start
// in between (which may have written data) makes it stale.
func TestCopyIsCurrentComparesBootCounters(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	live, err := Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = live.Close() })
	if _, err := Migrate(ctx, live, filepath.Join(dir, "backups"), nil); err != nil {
		t.Fatal(err)
	}
	snapshot := func(name string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if _, err := live.ExecContext(ctx, "VACUUM INTO ?", p); err != nil {
			t.Fatal(err)
		}
		return p
	}

	noCounter := snapshot("no-counter.db")
	if _, err := RecordBoot(ctx, live); err != nil {
		t.Fatal(err)
	}
	if ok, why := copyIsCurrent(ctx, live, noCounter); ok || why == "" {
		t.Fatalf("copyIsCurrent() once the server started = %v, %q; want false and a reason", ok, why)
	}

	counted := snapshot("counted.db")
	if ok, why := copyIsCurrent(ctx, live, counted); !ok {
		t.Fatalf("copyIsCurrent() with equal counters = false (%s); want true", why)
	}

	if _, err := RecordBoot(ctx, live); err != nil {
		t.Fatal(err)
	}
	if ok, _ := copyIsCurrent(ctx, live, counted); ok {
		t.Fatal("copyIsCurrent() after another start = true; want false")
	}
}

// The database path goes into a file: URI, so the characters that would make
// SQLite read another file are refused before anything opens it.
func TestDatabasePathCharactersRefused(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	for _, name := range []string{"a%41b.db", "a?b.db", "a#b.db"} {
		p := filepath.Join(dir, name)
		if db, err := Open(p); err == nil {
			_ = db.Close()
			t.Errorf("Open(%q): want an error, got nil", name)
		} else if !strings.Contains(err.Error(), "must not") {
			t.Errorf("Open(%q) error = %v; want it to say which characters are refused", name, err)
		}
		if err := CheckBeforeOpen(ctx, p, filepath.Join(dir, "backups")); err == nil {
			t.Errorf("CheckBeforeOpen(%q): want an error, got nil", name)
		}
	}
}
