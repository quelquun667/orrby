package db

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// generatedQuery returns the SQL text sqlc generated for the constant name
// of store/<file>: the plan tests read the queries the code runs.
func generatedQuery(t *testing.T, file, name string) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "store/"+file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			v := s.(*ast.ValueSpec)
			if len(v.Names) == 1 && v.Names[0].Name == name {
				q, err := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				return q
			}
		}
	}
	t.Fatalf("no query %s in %s", name, file)
	return ""
}

var (
	sliceParam = regexp.MustCompile(`/\*SLICE:\w+\*/\?`)
	numParam   = regexp.MustCompile(`\?(\d+)`)
)

// queryPlan returns the lines of EXPLAIN QUERY PLAN for a generated query,
// every parameter bound to 1.
func queryPlan(t *testing.T, file, name string) []string {
	t.Helper()
	db := historyBase(t)
	q := sliceParam.ReplaceAllString(generatedQuery(t, file, name), "1")
	n := 0
	for _, m := range numParam.FindAllStringSubmatch(q, -1) {
		i, _ := strconv.Atoi(m[1])
		n = max(n, i)
	}
	args := make([]any, n)
	for i := range args {
		args[i] = 1
	}
	rows, err := db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+q, args...)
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
	return plan
}

// checkPlan fails when the plan scans a table of avoid, or misses one of
// the indexes of want.
func checkPlan(t *testing.T, plan []string, want []string, avoid ...string) {
	t.Helper()
	all := strings.Join(plan, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("the plan does not use %s:\n%s", w, all)
		}
	}
	for _, line := range plan {
		for _, a := range avoid {
			if strings.HasPrefix(line, a) || strings.Contains(line, "INDEX "+a+" ") {
				t.Errorf("the plan reads %s: %s", a, line)
			}
		}
	}
}

// Activity of a folder reads the lines of that folder (in it, or moved out
// of it), not every line of the space in the window.
func TestHistoryFolderChangesUseTheFolderIndexes(t *testing.T) {
	checkPlan(t, queryPlan(t, "history.sql.go", "historyFolderChanges"),
		[]string{"node_history_parent", "node_history_prev"}, "SCAN node_history", "node_history_at")
}

// Activity of a space root reads the lines at the root and the moves out
// of it, not every line of the space in the window.
func TestHistoryRootChangesUseTheRootIndexes(t *testing.T) {
	checkPlan(t, queryPlan(t, "history.sql.go", "historyRootChanges"),
		[]string{"node_history_parent", "node_history_root_out"}, "SCAN node_history", "node_history_at")
}

// The authors of a file's versions are read through node_events_node
// (space_id, node_id), not by scanning the event log.
func TestHistoryVersionAuthorsUseTheNodeIndex(t *testing.T) {
	checkPlan(t, queryPlan(t, "history_read.sql.go", "historyVersionAuthors"),
		[]string{"node_events_node"}, "SCAN e", "SCAN node_events")
}
