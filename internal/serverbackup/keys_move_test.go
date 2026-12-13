package serverbackup

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The guard of the storage move's inventory: every table of KeyColumns (the
// objects a backup holds) is read by one of the move's StorageMoveMissing*
// queries (the objects it copies), by StorageMoveTotals (what it shows) and
// by StorageMoveUnnamedKeys (what it may leave behind). A key column added
// later, backed up but not copied, would lose its objects at the switch,
// then when the old storage is erased (1.10.0 review, CROIS M-2).
func TestKeyColumnsCoverTheMove(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "db", "queries", "storage_move.sql"))
	if err != nil {
		t.Fatal(err)
	}
	queries := map[string]string{}
	for _, part := range strings.Split(string(b), "-- name: ")[1:] {
		name, body, _ := strings.Cut(part, " ")
		queries[name] = body
	}
	reads := func(body, table string) bool {
		return regexp.MustCompile(`(?i)\bFROM\s+` + regexp.QuoteMeta(table) + `\b`).MatchString(body)
	}
	missing := 0
	for _, c := range KeyColumns {
		copied := false
		for name, body := range queries {
			if strings.HasPrefix(name, "StorageMoveMissing") && reads(body, c.Table) {
				missing++
				copied = true
				break
			}
		}
		if !copied {
			t.Errorf("%s.%s is backed up but no StorageMoveMissing* query reads it: the move would not copy its objects", c.Table, c.Column)
		}
		for _, q := range []string{"StorageMoveTotals", "StorageMoveUnnamedKeys"} {
			if body, ok := queries[q]; !ok {
				t.Fatalf("no query %s in storage_move.sql", q)
			} else if !reads(body, c.Table) {
				t.Errorf("%s.%s is backed up but %s does not read it", c.Table, c.Column, q)
			}
		}
	}
	if missing == 0 {
		t.Fatal("no StorageMoveMissing* query found")
	}
}
