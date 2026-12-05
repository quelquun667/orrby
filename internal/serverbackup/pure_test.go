package serverbackup

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestCheckPassphrase(t *testing.T) {
	for p, ok := range map[string]bool{
		"":                           false,
		"elevenchars":                false,
		"twelve chars":               true,
		"   elevenchars   ":          false, // spaces at both ends do not count
		"éééééé":               false, // six letters with separate accents: 6 after NFC
		"ééééééééééé":                false,
		"éééééééééééé":               true,
		strings.Repeat(" ", 20):      false,
		strings.Repeat("\u200b", 20): false, // invisible only
		"mot de passe très long":     true,
	} {
		if err := CheckPassphrase(p); (err == nil) != ok {
			t.Errorf("%q: %v", p, err)
		} else if err != nil && !errors.Is(err, ErrPassphraseTooShort) {
			t.Errorf("%q: %v", p, err)
		}
	}
}

func TestNames(t *testing.T) {
	at := time.Date(2026, 12, 5, 3, 4, 5, 999, time.FixedZone("CET", 3600))
	name := FileName(at)
	if name != "orrby-backup-20261205T020405Z.orrby" {
		t.Fatal(name)
	}
	got, ok := ParseName(name)
	if !ok || !got.Equal(at.Truncate(time.Second)) {
		t.Fatalf("ParseName: %v, %v", got, ok)
	}
	for _, bad := range []string{
		"", "orrby-backup-20261205T020405Z.orrby.tmp", "orrby-backup-20261205T020405Z.orrby/",
		"../orrby-backup-20261205T020405Z.orrby", "x/orrby-backup-20261205T020405Z.orrby",
		"orrby-backup-20261305T020405Z.orrby", "orrby-backup-20261205T250405Z.orrby",
		"orrby-backup-20261205T020405.orrby", "orrby-backup-20261205t020405z.orrby",
		"orrby-backup-20261205T020405Z.ORRBY", "orrby-1-to-2-20261205T020405Z.db",
	} {
		if _, ok := ParseName(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestToRemove(t *testing.T) {
	n := func(day int) string { return FileName(time.Date(2026, 12, day, 3, 0, 0, 0, time.UTC)) }
	names := []string{n(3), "notes.txt", n(1), n(5), n(2), n(4), n(4), "orrby-backup-x.orrby"}
	if got, want := ToRemove(names, 3, n(5)), []string{n(2), n(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("keep 3: %v, want %v", got, want)
	}
	// The new one sorts first after a clock that went back: it is kept,
	// and counts in keep.
	if got, want := ToRemove(names, 2, n(1)), []string{n(4), n(3), n(2)}; !reflect.DeepEqual(got, want) {
		t.Errorf("keep 2, protect the oldest: %v, want %v", got, want)
	}
	if got := ToRemove(names, 90, ""); len(got) != 0 {
		t.Errorf("keep 90: %v", got)
	}
	if got, want := ToRemove(names, 0, ""), []string{n(4), n(3), n(2), n(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("keep 0 counts as 1: %v", got)
	}
	if got := ToRemove([]string{"notes.txt", n(1)}, 1, n(1)); len(got) != 0 {
		t.Errorf("only the protected one: %v", got)
	}
	// An archive named by hand (orrby backup --out manuelle.orrby) is
	// neither counted in keep nor removed.
	if got, want := ToRemove([]string{"manuelle.orrby", n(1), n(2)}, 2, n(2)), []string(nil); !reflect.DeepEqual(got, want) {
		t.Errorf("keep 2 with an archive named by hand: %v, want none", got)
	}
	if got, want := ToRemove([]string{"manuelle.orrby", n(1), n(2)}, 1, n(2)), []string{n(1)}; !reflect.DeepEqual(got, want) {
		t.Errorf("keep 1 with an archive named by hand: %v, want %v", got, want)
	}
}

// keyColumnPattern finds, in a migration of an addon, a column named as a
// key of an object (keyColumnName).
var keyColumnPattern = regexp.MustCompile(`(?i)\b[a-z0-9_]*(object_key|blob_key|storage_key)\b`)

// The guard of the inventory of keys: every column of the migrated schema
// named as a key of an object (keyColumnName) is either backed up
// (KeyColumns) or left out with a reason (notBackedUp); no migration of an
// addon names one, since the cleanup of orphans would not know it.
func TestKeyColumnsCoverTheSchema(t *testing.T) {
	s := newServer(t)
	listed := map[string]bool{}
	for _, c := range KeyColumns {
		listed[c.Table+"."+c.Column] = true
	}
	for c := range notBackedUp {
		listed[c] = true
	}
	found := map[string]bool{}
	rows, err := s.conn.QueryContext(t.Context(), `SELECT m.name, p.name FROM sqlite_master m, pragma_table_info(m.name) p
		WHERE m.type = 'table' ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			t.Fatal(err)
		}
		if keyColumnName(column) {
			found[table+"."+column] = true
			if !listed[table+"."+column] {
				t.Errorf("%s.%s names objects of the storage: add it to KeyColumns, or to notBackedUp with a reason", table, column)
			}
		}
	}
	for c := range listed {
		if !found[c] {
			t.Errorf("%s is listed but not in the schema", c)
		}
	}
	files, err := filepath.Glob(filepath.Join("..", "addons", "*", "migrations", "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migration of an addon found: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f) //nolint:gosec // G304: the repository's migrations
		if err != nil {
			t.Fatal(err)
		}
		if m := keyColumnPattern.Find(b); m != nil {
			t.Errorf("%s names %s: the backup and the cleanup of orphans know only the core's keys", f, m)
		}
	}
}
