//go:build addontest

package addonhost

import (
	"net/http"
	"strings"
	"testing"
)

// An erase carries the state it was chosen from (#173): one chosen on a
// removed component that another admin, or the command, added again since
// is refused whole, before the copy, and erases nothing of what was added
// meanwhile.

const eraseNotesFromRemoved = `{"changes":[{"id":"notes","action":"remove","data":"erase","confirmName":"notes","from":"removed"}]}`

func TestStaleEraseRefused(t *testing.T) {
	e, _ := newRemovedEnv(t)
	// Admin A opens the dialog of the removed Notes: 2 notes.
	if got := e.impactCounts("notes")["addon_notes_impact_notes"]; got != 2 {
		t.Fatalf("impact of the removed notes: %d notes, want 2", got)
	}
	// Admin B adds Notes again and writes a note before A saves.
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"}]}`), http.StatusOK)
	e.want(e.do(http.MethodPost, "/api/v1/addons/notes/notes", `{"title":"Nouvelle","body":"écrite après"}`, e.admin), http.StatusCreated)
	before := dataOf(t, e.db, "notes")
	notesBefore := count(t, e.db, `SELECT count(*) FROM a_notes_notes`)
	sampleBefore := dataOf(t, e.db, "sample")
	copies := e.backupCount()

	// A saves: 409, Notes still runs with its three notes, nothing copied.
	// With sample in the same plan: the whole plan is refused.
	e.wantError(e.apply(e.admin, eraseNotesFromRemoved), http.StatusConflict, "addon_changed")
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":"removed"},`+
		`{"id":"notes","action":"remove","data":"erase","confirmName":"notes","from":"removed"}]}`), http.StatusConflict, "addon_changed")
	if got := dataOf(t, e.db, "notes"); got != before || got.Row != "added" {
		t.Fatalf("notes after the stale erase: %+v, was %+v", got, before)
	}
	if n := count(t, e.db, `SELECT count(*) FROM a_notes_notes`); n != notesBefore || n != 3 {
		t.Fatalf("%d notes after the stale erase, want %d (3)", n, notesBefore)
	}
	if got := dataOf(t, e.db, "sample"); got != sampleBefore {
		t.Fatalf("sample erased with a refused plan: %+v, was %+v", got, sampleBefore)
	}
	if e.backupCount() != copies {
		t.Fatalf("%d copies after a refused erase, want %d", e.backupCount(), copies)
	}
	e.want(e.do(http.MethodGet, "/api/v1/addons/notes/notes", "", e.admin), http.StatusOK)
	if logs := e.logs.String(); !strings.Contains(logs, `msg="addon change refused" by="user admin (1)" changes="erase notes"`) {
		t.Errorf("the refusal is not logged:\n%s", logs)
	}

	// The reverse: an erase chosen on the added card of a component that
	// another admin removed since is refused too.
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":"added"}]}`),
		http.StatusConflict, "addon_changed")
	if got := dataOf(t, e.db, "sample"); got != sampleBefore {
		t.Fatalf("sample after a refused erase: %+v", got)
	}

	// From the state it is in, the erase goes through: added Notes is
	// removed and erased, the removed sample erased.
	e.want(e.apply(e.admin, e.erases(e.erase("notes", "added"))), http.StatusOK)
	e.want(e.apply(e.admin, e.erases(e.erase("sample", "removed"))), http.StatusOK)
	for _, id := range []string{"notes", "sample"} {
		if got := dataOf(t, e.db, id); got != (addonData{}) {
			t.Fatalf("left of %s after its erase: %+v", id, got)
		}
	}
	if e.backupCount() != copies+2 {
		t.Fatalf("%d copies, want %d", e.backupCount(), copies+2)
	}
}

// An erase without from, or with another value, is a bad request: nothing
// erased, nothing copied.
func TestEraseNeedsFrom(t *testing.T) {
	e, _ := newRemovedEnv(t)
	kept := dataOf(t, e.db, "sample")
	copies := e.backupCount()
	for _, body := range []string{
		`{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample"}]}`,
		`{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":"absent"}]}`,
		`{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":""}]}`,
		`{"changes":[{"id":"notes","action":"add","from":"gone"}]}`,
	} {
		e.wantError(e.apply(e.admin, body), http.StatusBadRequest, "bad_request")
	}
	if got := dataOf(t, e.db, "sample"); got != kept || e.backupCount() != copies {
		t.Fatalf("a bad request changed something: %+v, %d copies (was %d)", got, e.backupCount(), copies)
	}
	// from is optional elsewhere, and checked when given.
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add","from":"removed"}]}`), http.StatusOK)
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"notes","action":"remove","data":"keep","from":"removed"}]}`),
		http.StatusConflict, "addon_changed")
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"remove","from":"added"}]}`), http.StatusOK)
}
