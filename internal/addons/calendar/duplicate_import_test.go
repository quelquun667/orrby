package calendar

import (
	"net/http"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/dataport"
)

// TestImportDuplicateUID: two events of one UID in a file imported: the
// first one is kept, the second skipped duplicate.
func TestImportDuplicateUID(t *testing.T) {
	e := newImportEnv(t)
	data := calendarOf(
		vevent("UID:a", "SUMMARY:First", "DTSTART:20261204T090000Z", "DTEND:20261204T100000Z"),
		vevent("UID:a", "SUMMARY:Second", "DTSTART:20261205T090000Z", "DTEND:20261205T100000Z"))
	res := e.importFile(alex, "merge", data, http.StatusOK)
	if res.Added != 1 || len(res.Skipped) != 1 || res.Skipped[0] != (dataport.Skipped{Name: "Second", Reason: dataport.Duplicate}) {
		t.Fatalf("result %+v", res)
	}
	if got := e.window(alex, "2026-12-01T00:00:00Z", "2026-12-31T00:00:00Z"); len(got) != 1 || got[0].Title != "First" {
		t.Errorf("events %+v", got)
	}
}
