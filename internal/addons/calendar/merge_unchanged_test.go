package calendar

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestMergeOfTheExportWritesNothing (#80, the same question as the
// Reminders): the export imported again with merge writes no event, those
// of devices included: revisions (ETags) and texts stay.
func TestMergeOfTheExportWritesNothing(t *testing.T) {
	e := newImportEnv(t)
	e.create(alex, meeting)
	for n, b := range corpus(t) {
		if _, err := e.put(n, b, addon.SyncPut{}); err != nil {
			t.Logf("%s: %v", n, err)
		}
	}
	revs := func() map[string]int64 {
		out := map[string]int64{}
		rows, err := e.db.QueryContext(t.Context(), `SELECT coalesce(uid, ''), revision FROM a_calendar_events`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var uid string
			var rev int64
			if err := rows.Scan(&uid, &rev); err != nil {
				t.Fatal(err)
			}
			out[uid] = rev
		}
		return out
	}
	before := revs()
	res := e.importFile(alex, "merge", e.export(alex), http.StatusOK)
	if res.Updated != 0 || res.Added != 0 || res.Unchanged != len(before) {
		t.Errorf("merge of the export = added %d updated %d unchanged %d, want 0 0 %d", res.Added, res.Updated, res.Unchanged, len(before))
	}
	for uid, r := range revs() {
		if r != before[uid] {
			t.Errorf("%s: revision %d -> %d", uid, before[uid], r)
		}
	}

	// A line changed in a device's event, then in an occurrence changed on
	// its own: updated, and counted alone.
	for _, at := range []string{"UID:count-weekly@example.com\r\n", "RECURRENCE-ID"} {
		body := e.export(alex)
		i := strings.Index(body, at)
		if i < 0 {
			t.Fatalf("%q not in the export", at)
		}
		from := strings.LastIndex(body[:i], "BEGIN:VEVENT\r\n")
		uid := ""
		for _, line := range strings.Split(body[from:i+strings.Index(body[i:], "END:VEVENT\r\n")], "\r\n") {
			if u, ok := strings.CutPrefix(line, "UID:"); ok {
				uid = u
			}
		}
		was := revs()
		res := e.importFile(alex, "merge", body[:i]+"X-ALEX-NOTE:ajout\r\n"+body[i:], http.StatusOK)
		if res.Updated != 1 || res.Unchanged != len(was)-1 {
			t.Errorf("%s changed in the file: %+v", uid, res)
		}
		for u, r := range revs() {
			if (r != was[u]) != (u == uid) {
				t.Errorf("%s changed in the file: %s revision %d -> %d", uid, u, was[u], r)
			}
		}
	}
}
