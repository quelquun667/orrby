package api

import (
	"database/sql"
	"strings"
	"testing"
)

// A search of 2 characters reads the names of the caller's spaces only: from
// their nodes (nodes_parent) to their index row (nodes_name_fts_rows), never
// a scan of the index content nor a temporary index over it, which SQLite
// built at each scan over every name of the server (#355).
func TestSearchScanReadsOnlyTheSpacesNames(t *testing.T) {
	f := newFilesTest(t)
	rows, err := f.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+scanSQL, sql.Named("scope", `{"spaces":[1]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(plan, "; ")
	t.Log(all)
	if strings.Contains(all, "AUTOMATIC") || strings.Contains(all, "SCAN c") || strings.Contains(all, "SCAN n ") ||
		!strings.Contains(all, "nodes_parent") {
		t.Errorf("plan = %s; want the nodes of the spaces by nodes_parent, then their index rows by key", all)
	}
}
