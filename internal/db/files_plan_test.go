package db

import (
	"strings"
	"testing"
)

// The child counts of a listing read the grandchildren of a folder: the
// folders through nodes_parent (space_id, parent_id), then the children of
// each of them through the same index, never by scanning the nodes of the
// space or the table (#348: about 6 s for a folder of 1,000 subfolders in a
// space of 51,000 nodes, when the children were scanned once per folder).
func TestListGrandchildrenReadsBothSidesThroughTheParentIndex(t *testing.T) {
	plan := queryPlan(t, "files.sql.go", "listGrandchildren")
	checkPlan(t, plan, nil, "SCAN")
	for _, table := range []string{"c", "p"} {
		want := "SEARCH " + table + " USING INDEX nodes_parent (space_id=? AND parent_id=?)"
		if !strings.Contains(strings.Join(plan, "\n"), want) {
			t.Errorf("the plan does not contain %q:\n%s", want, strings.Join(plan, "\n"))
		}
	}
}
