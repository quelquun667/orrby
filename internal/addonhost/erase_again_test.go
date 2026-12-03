//go:build addontest

package addonhost

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// An erase chosen on a removed component that another admin added again,
// filled and removed again before it was saved (#173): the state is
// "removed" again, but its addedAt is not the one seen, and the erase is
// refused whole, before the copy, with nothing erased of what was added
// meanwhile.
func TestEraseRefusedAfterAddedAgain(t *testing.T) {
	e, _ := newRemovedEnv(t)
	// Admin A opens the dialog of the removed Notes and types its name.
	stale := e.erase("notes", "removed")
	// The command counts with the same state and date as the page shows.
	imp, err := e.reg.Impact(context.Background(), "notes")
	if err != nil || imp.From != api.AddonFromRemoved || imp.AddedAt == "" || !strings.Contains(stale, `"addedAt":"`+imp.AddedAt+`"`) {
		t.Fatalf("impact of the removed notes: %+v, %v; the page saw %s", imp, err, stale)
	}
	// Admin B adds Notes again, writes a note, and removes it, data kept.
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"add"}]}`), http.StatusOK)
	e.want(e.do(http.MethodPost, "/api/v1/addons/notes/notes", `{"title":"Nouvelle","body":"écrite après"}`, e.admin), http.StatusCreated)
	e.want(e.apply(e.admin, `{"changes":[{"id":"notes","action":"remove","data":"keep"}]}`), http.StatusOK)
	before := dataOf(t, e.db, "notes")
	if before.Row != "removed" {
		t.Fatalf("notes once removed again: %+v", before)
	}
	sampleBefore := dataOf(t, e.db, "sample")
	copies := e.backupCount()

	// A saves: 409, nothing erased (the note written by B included), no copy.
	// With sample in the same plan: the whole plan is refused.
	e.wantError(e.apply(e.admin, e.erases(stale)), http.StatusConflict, "addon_changed")
	e.wantError(e.apply(e.admin, e.erases(e.erase("sample", "removed"), stale)), http.StatusConflict, "addon_changed")
	if got := dataOf(t, e.db, "notes"); got != before {
		t.Fatalf("notes after the stale erase: %+v, was %+v", got, before)
	}
	if n := count(t, e.db, `SELECT count(*) FROM a_notes_notes`); n != 3 {
		t.Fatalf("%d notes after the stale erase, want 3", n)
	}
	if got := dataOf(t, e.db, "sample"); got != sampleBefore {
		t.Fatalf("sample erased with a refused plan: %+v, was %+v", got, sampleBefore)
	}
	if e.backupCount() != copies {
		t.Fatalf("%d copies after a refused erase, want %d", e.backupCount(), copies)
	}
	if logs := e.logs.String(); !strings.Contains(logs, `msg="addon change refused" by="user admin (1)" changes="erase notes"`) ||
		!strings.Contains(logs, "it is added at") {
		t.Errorf("the refusal is not logged with the dates:\n%s", logs)
	}

	// Chosen on what the list shows now, the erase goes through.
	e.want(e.apply(e.admin, e.erases(e.erase("notes", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "notes"); got != (addonData{}) {
		t.Fatalf("left of notes after its erase: %+v", got)
	}
	if e.backupCount() != copies+1 {
		t.Fatalf("%d copies, want %d", e.backupCount(), copies+1)
	}
}

// A component without a row (only a secret left) has no addedAt: an erase
// chosen then is refused once another admin added and removed it (its row
// has one now), and goes through while it still has none.
func TestEraseWithoutRowRefusedAfterAdded(t *testing.T) {
	e, _ := newRemovedEnv(t)
	e.exec(`INSERT INTO secrets (name, value) VALUES ('addon.never.token', x'01')`)
	stale := e.erase("never", "removed")
	if strings.Contains(stale, "addedAt") {
		t.Fatalf("never has no row, its erase says %s", stale)
	}
	e.want(e.apply(e.admin, `{"changes":[{"id":"never","action":"add"}]}`), http.StatusOK)
	e.want(e.apply(e.admin, `{"changes":[{"id":"never","action":"remove"}]}`), http.StatusOK)
	before := dataOf(t, e.db, "never")
	copies := e.backupCount()
	e.wantError(e.apply(e.admin, e.erases(stale)), http.StatusConflict, "addon_changed")
	if got := dataOf(t, e.db, "never"); got != before || got.Row != "removed" || got.Secrets != 1 {
		t.Fatalf("never after the stale erase: %+v, was %+v", got, before)
	}
	if e.backupCount() != copies {
		t.Fatalf("%d copies after a refused erase, want %d", e.backupCount(), copies)
	}
	// The reverse: an addedAt sent for a component without row.
	e.want(e.apply(e.admin, e.erases(e.erase("never", "removed"))), http.StatusOK)
	e.exec(`INSERT INTO secrets (name, value) VALUES ('addon.never.token', x'01')`)
	e.wantError(e.apply(e.admin, `{"changes":[{"id":"never","action":"remove","data":"erase","confirmName":"never","from":"removed","addedAt":"2026-11-15T10:00:00Z"}]}`),
		http.StatusConflict, "addon_changed")
	e.want(e.apply(e.admin, e.erases(e.erase("never", "removed"))), http.StatusOK)
	if got := dataOf(t, e.db, "never"); got != (addonData{}) {
		t.Fatalf("left of never after its erase: %+v", got)
	}
}

// addedAt goes with an erase only, as a date in RFC 3339: anything else is
// a bad request, nothing erased, nothing copied.
func TestEraseAddedAtShape(t *testing.T) {
	e, _ := newRemovedEnv(t)
	kept := dataOf(t, e.db, "sample")
	copies := e.backupCount()
	for _, body := range []string{
		`{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":"removed","addedAt":"yesterday"}]}`,
		`{"changes":[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":"removed","addedAt":""}]}`,
		`{"changes":[{"id":"sample","action":"remove","data":"keep","addedAt":"2026-11-15T10:00:00Z"}]}`,
		`{"changes":[{"id":"notes","action":"add","addedAt":"2026-11-15T10:00:00Z"}]}`,
	} {
		e.wantError(e.apply(e.admin, body), http.StatusBadRequest, "bad_request")
	}
	if got := dataOf(t, e.db, "sample"); got != kept || e.backupCount() != copies {
		t.Fatalf("a bad request changed something: %+v, %d copies (was %d)", got, e.backupCount(), copies)
	}
}
