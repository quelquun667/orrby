package db

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

// RecordBootOf renews the counter of the row of an unfinished update of the
// addons only for the same version and the previous counter; any other value
// of the row, JSON or not, is left as it is and never fails the start.
func TestRecordBootOfRenewsOnlyTheRowOfTheSameVersionAndPreviousStart(t *testing.T) {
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
	read := func() string {
		t.Helper()
		var v string
		if err := live.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, UpdateCopyKey).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	n, err := RecordBoot(ctx, live) // the counter now holds n
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, row, version string
		renewed            bool
	}{
		{"same version, previous start", `{"copy":"a.db","version":"1.3.0","boot":%d}`, "1.3.0", true},
		{"another version", `{"copy":"a.db","version":"1.2.0","boot":%d}`, "1.3.0", false},
		{"older start", `{"copy":"a.db","version":"1.3.0","boot":%d}`, "1.3.0", false},
		{"no version given", `{"copy":"a.db","version":"1.3.0","boot":%d}`, "", false},
		{"not JSON", `not json`, "1.3.0", false},
	}
	for _, c := range cases {
		prev := n // the counter of the start before the next one
		if c.name == "older start" {
			prev = n - 1
		}
		row := c.row
		if row != "not json" {
			row = fmt.Sprintf(row, prev)
		}
		if _, err := live.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, UpdateCopyKey, row); err != nil {
			t.Fatal(err)
		}
		n, err = RecordBootOf(ctx, live, c.version)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		got := read()
		if c.renewed {
			if want := fmt.Sprintf(`{"copy":"a.db","version":"1.3.0","boot":%d}`, n); got != want {
				t.Fatalf("%s: row %s, want %s", c.name, got, want)
			}
		} else if got != row {
			t.Fatalf("%s: row changed to %s, want %s", c.name, got, row)
		}
	}
}
