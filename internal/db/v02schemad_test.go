package db

import (
	"strings"
	"testing"
)

// The type a file gets from its content (the preview worker, for a file of
// a mounted space first named by its extension) writes one "content"
// change to the feed: an addon that follows a type learns of the file.
// An update of the content that also sets the type writes one change, not
// two; a folder, a file in the trash or a type set again unchanged, none.
func TestTypeReadFromContentIsAChange(t *testing.T) {
	db := v02Base(t)
	mustExec(t, db,
		`UPDATE nodes SET mime = 'application/octet-stream' WHERE id IN ('mf', 'g')`,
		`DELETE FROM node_changes`,
		`UPDATE nodes SET mime = 'video/x-matroska' WHERE id = 'mf'`,
		`UPDATE nodes SET mime = 'video/x-matroska' WHERE id = 'mf'`,
		`UPDATE nodes SET mime = 'video/mp4', size = 2 WHERE id = 'g'`,
		`UPDATE nodes SET mime = 'inode/directory' WHERE id = 'm'`,
		`UPDATE nodes SET deleted_at = unixepoch() WHERE id = 'f'`,
		`UPDATE nodes SET mime = 'application/pdf' WHERE id = 'f'`,
	)
	rows, err := db.QueryContext(t.Context(), `SELECT node_id || ':' || kind FROM node_changes ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := "mf:content g:content f:trash"; strings.Join(got, " ") != want {
		t.Errorf("changes = %q, want %q", strings.Join(got, " "), want)
	}
}
