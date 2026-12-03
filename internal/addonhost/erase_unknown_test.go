//go:build addontest

package addonhost

import (
	"net/http"
	"strings"
	"testing"
)

// A table named like the component's that its manifest does not own (left
// by another version of it, or made by hand): the erase is refused whole
// with 409 addon_unknown_tables and a message that says what to do,
// nothing erased, no copy, and the log names the table.
func TestEraseUnknownTableRefused(t *testing.T) {
	e, _ := newRemovedEnv(t)
	e.exec(`CREATE TABLE a_notes_old (id INTEGER PRIMARY KEY)`)
	notes, sample := dataOf(t, e.db, "notes"), dataOf(t, e.db, "sample")
	copies := e.backupCount()
	rec := e.apply(e.admin, e.erases(e.erase("sample", "removed"), e.erase("notes", "removed")))
	e.wantError(rec, http.StatusConflict, "addon_unknown_tables")
	if !strings.Contains(rec.Body.String(), "Remove it with its data kept for now") {
		t.Errorf("the answer does not say what to do: %s", rec.Body.String())
	}
	if dataOf(t, e.db, "notes") != notes || dataOf(t, e.db, "sample") != sample || e.backupCount() != copies {
		t.Fatalf("a refused erase changed something: notes %+v, sample %+v, %d copies (was %d)",
			dataOf(t, e.db, "notes"), dataOf(t, e.db, "sample"), e.backupCount(), copies)
	}
	if logs := e.logs.String(); !strings.Contains(logs, `msg="addon change refused"`) || !strings.Contains(logs, "a_notes_old") {
		t.Errorf("the refusal does not name the table:\n%s", logs)
	}
}
