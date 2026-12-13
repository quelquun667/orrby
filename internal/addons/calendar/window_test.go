package calendar

import (
	"fmt"
	"net/http"
	"runtime"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// fullWindow is the window worked out the plain way, as it was before the
// merge: every occurrence of every series, the changed ones, all sorted,
// then cut. window must answer the same, in the same order.
func fullWindow(t *testing.T, e *env, owner addon.UserID, from, to time.Time, limit int) ([]shown, bool) {
	t.Helper()
	ctx := t.Context()
	rows, err := e.db.QueryContext(ctx, `SELECT `+columns+` FROM a_calendar_events WHERE owner_id = ?`, int64(owner))
	if err != nil {
		t.Fatal(err)
	}
	events := map[int64]event{}
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			t.Fatal(err)
		}
		events[ev.id] = ev
	}
	_ = rows.Close()
	xrows, err := e.db.QueryContext(ctx, `SELECT `+exceptionColumns+` FROM a_calendar_exceptions WHERE owner_id = ?`, int64(owner))
	if err != nil {
		t.Fatal(err)
	}
	skip := map[int64]map[string]bool{}
	var moved []exception
	for xrows.Next() {
		x, err := scanException(xrows)
		if err != nil {
			t.Fatal(err)
		}
		if skip[x.eventID] == nil {
			skip[x.eventID] = map[string]bool{}
		}
		skip[x.eventID][x.occurrence] = true
		if !x.cancelled && meets(time.UnixMilli(x.startAt), time.UnixMilli(x.endAt), from, to) {
			moved = append(moved, x)
		}
	}
	_ = xrows.Close()
	out := []shown{}
	for _, ev := range events {
		for _, o := range ev.series().expand(from, to, skip[ev.id], 1<<30) {
			out = append(out, shown{e: ev, o: o, key: sortKey(ev.title)})
		}
	}
	for _, x := range moved {
		ev := events[x.eventID]
		if c, err := recur.ParseStored(x.occurrence); err == nil && ev.series().ended(c) {
			continue
		}
		ev.fields = x.fields
		out = append(out, shown{e: ev, moved: true, key: sortKey(x.title), o: occurrence{key: x.occurrence, t: x.times,
			start: time.UnixMilli(x.startAt), end: time.UnixMilli(x.endAt)}})
	}
	sortShown(out)
	if len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

// shownLine is what a test compares of an occurrence in a window.
func shownLine(s shown) string {
	return fmt.Sprintf("%d %s %s %s %v %q", s.e.id, s.o.key, s.o.start.UTC().Format(time.RFC3339), s.o.end.UTC().Format(time.RFC3339), s.moved, s.e.title)
}

func body(title, start, startTime, end, endTime, tz, repeat, extra string) string {
	return fmt.Sprintf(`{"title":%q,"start":{"date":%q,"time":%q},"end":{"date":%q,"time":%q},"tz":%q,"repeat":%q%s}`,
		title, start, startTime, end, endTime, tz, repeat, extra)
}

// The merge answers exactly what sorting every occurrence answers, at every
// limit: series of every repeat and zone, titles that differ only by case,
// days over whole days, occurrences deleted, occurrences moved (one into
// the window from a series that starts after it, one past the last day).
func TestWindowMatchesTheFullSort(t *testing.T) {
	e := newEnv(t)
	daily := e.create(alex, body("Café", "2026-10-01", "08:00", "2026-10-01", "08:30", "Europe/Paris", "daily", ""))
	e.create(alex, body("café", "2026-10-02", "08:00", "2026-10-02", "09:00", "Europe/Paris", "weekly", ""))
	e.create(alex, body("Revue", "2026-01-31", "14:00", "2026-01-31", "15:00", "America/New_York", "monthly", ""))
	e.create(alex, body("Bilan", "2024-02-29", "00:00", "2024-03-01", "00:00", "Europe/Paris", "yearly", `,"allDay":true`))
	e.create(alex, body("Séjour", "2026-10-30", "00:00", "2026-11-02", "00:00", "Asia/Tokyo", "weekly", `,"allDay":true`))
	night := e.create(alex, body("Nuit", "2026-10-05", "23:00", "2026-10-06", "01:00", "Pacific/Auckland", "daily", `,"until":"2026-12-15"`))
	e.create(alex, body("Dentiste", "2026-11-20", "10:00", "2026-11-20", "10:30", "Europe/Paris", "none", ""))
	e.create(alex, body("Repère", "2026-11-20", "10:00", "2026-11-20", "10:00", "Europe/Paris", "none", ""))
	later := e.create(alex, body("Plus tard", "2027-06-01", "09:00", "2027-06-01", "10:00", "Europe/Paris", "weekly", ""))
	e.create(camille, body("Café", "2026-10-01", "08:00", "2026-10-01", "08:30", "Europe/Paris", "daily", ""))
	// Deleted, moved to the same moment as another, and moved past the end.
	e.must(alex, http.MethodDelete, "/events/"+daily.ID+"?occurrence=2026-11-03T08:00", "", http.StatusNoContent, nil)
	e.must(alex, http.MethodPatch, "/events/"+daily.ID+"?occurrence=2026-11-04T08:00",
		`{"start":{"date":"2026-11-20","time":"10:00"},"end":{"date":"2026-11-20","time":"10:30"},"title":"Dentiste"}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+later.ID+"?occurrence=2027-06-08T09:00",
		`{"start":{"date":"2026-11-21","time":"09:00"},"end":{"date":"2026-11-21","time":"10:00"}}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+daily.ID+"?occurrence=2026-11-05T08:00",
		`{"title":"Café déplacé"}`, http.StatusOK, nil)
	// One of "Nuit" moved, then left past the last day of its series.
	e.must(alex, http.MethodPatch, "/events/"+night.ID+"?occurrence=2026-12-10T23:00",
		`{"start":{"date":"2026-11-22","time":"07:00"},"end":{"date":"2026-11-22","time":"08:00"}}`, http.StatusOK, nil)
	e.must(alex, http.MethodPatch, "/events/"+night.ID, `{"until":"2026-12-05"}`, http.StatusOK, nil)
	if n := e.countRows(`SELECT count(*) FROM a_calendar_exceptions WHERE event_id = ?`, night.ID); n != 1 {
		t.Fatalf("the moved occurrence of Nuit was not kept: %d", n)
	}

	windows := [][2]string{
		{"2026-11-01T00:00:00Z", "2027-02-28T00:00:00Z"},
		{"2026-11-20T09:00:00Z", "2026-11-20T09:30:00Z"},
		{"2026-10-25T00:00:00Z", "2026-11-08T00:00:00Z"},
		{"2028-02-20T00:00:00Z", "2028-03-10T00:00:00Z"},
	}
	for _, w := range windows {
		from, to := at(t, w[0]), at(t, w[1])
		for _, limit := range []int{1, 2, 3, 7, 50, 2000} {
			want, wantMore := fullWindow(t, e, alex, from, to, limit)
			got, more, err := window(t.Context(), e.db, []int64{defaultCal(t, e.db, alex).id}, from, to, limit)
			if err != nil {
				t.Fatal(err)
			}
			if more != wantMore || len(got) != len(want) {
				t.Fatalf("%v limit %d: %d occurrences (more %v), want %d (more %v)", w, limit, len(got), more, len(want), wantMore)
			}
			for i := range want {
				if shownLine(got[i]) != shownLine(want[i]) {
					t.Fatalf("%v limit %d, #%d:\n got %s\nwant %s", w, limit, i, shownLine(got[i]), shownLine(want[i]))
				}
			}
		}
	}
}

// seedDaily adds n daily series of owner at 09:00 to 10:00 in Paris from
// 1 January 2026, straight into the table, each counting bytes of text.
func (e *env) seedDaily(owner addon.UserID, n int, bytes int64) {
	e.t.Helper()
	loc, _ := recur.LoadZone("Europe/Paris")
	start := recur.Instant(recur.Civil{Year: 2026, Month: 1, Day: 1, Hour: 9}, loc)
	if _, err := e.db.ExecContext(e.t.Context(), `WITH RECURSIVE seq(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM seq WHERE i < ?)
		INSERT INTO a_calendar_events (id, owner_id, title, title_key, place, description, colour, text_bytes, all_day,
			start_local, end_local, tz, start_at, end_at, repeat, anchor_day, anchor_month, created_at, updated_at, calendar_id)
		SELECT 1000000 + i + ?, ?, 'Série ' || i, 'série ' || i, '', '', 'teal', ?, 0, '2026-01-01T09:00',
			'2026-01-01T10:00', 'Europe/Paris', ?, ?, 'daily', 1, 1, 0, 0, ? FROM seq`,
		n, int64(owner)*100000000, int64(owner), bytes, msOf(start), msOf(start.Add(time.Hour)),
		defaultCal(e.t, e.db, owner).id); err != nil {
		e.t.Fatal(err)
	}
}

// The ceiling of an account, 10 000 daily series, over the longest window
// (120 days, 1.2 million occurrences): the answer is the first 2 000, and
// the work is bounded by them. Before the merge it took 24 s and allocated
// 11.7 GiB.
func TestWindowIsBoundedByTheLimit(t *testing.T) {
	e := newEnv(t)
	e.seedDaily(alex, MaxEventsPerAccount, 8)
	from := at(t, "2026-11-01T00:00:00Z")
	to := from.Add(maxWindow)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	began := time.Now()
	got, more, err := window(t.Context(), e.db, []int64{defaultCal(t, e.db, alex).id}, from, to, maxLimit)
	took := time.Since(began)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("10 000 daily series over 120 days: %v, %.1f MiB allocated", took, float64(allocated)/(1<<20))
	if len(got) != maxLimit || !more {
		t.Fatalf("%d occurrences, more %v", len(got), more)
	}
	// 2 000 occurrences: the first five days, 09:00 Paris (08:00Z), in
	// order of title.
	if first, last := got[0], got[len(got)-1]; first.o.key != "2026-11-01T09:00" || first.e.title != "Série 1" ||
		first.o.start != at(t, "2026-11-01T08:00:00Z") || last.o.key != "2026-11-01T09:00" {
		t.Errorf("first %s, last %s", shownLine(first), shownLine(last))
	}
	// Same moment: by title, as text ("Série 10" before "Série 2").
	if got[1].e.title != "Série 10" || got[2].e.title != "Série 100" {
		t.Errorf("order at the same moment: %q, %q", got[1].e.title, got[2].e.title)
	}
	if limit := uint64(64 << 20); allocated > limit {
		t.Errorf("one view allocated %d MiB, more than %d", allocated>>20, limit>>20)
	}
}

// Only the keys of the exceptions in the dates of the window are read: a
// series with 1 000 occurrences deleted elsewhere costs nothing to a view.
func TestWindowKeysOnlyInTheWindow(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, body("Café", "2026-01-01", "08:00", "2026-01-01", "08:30", "Europe/Paris", "daily", ""))
	for _, day := range []string{"2026-03-01", "2026-03-10", "2026-03-11", "2026-03-20", "2026-04-30"} {
		e.must(alex, http.MethodDelete, "/events/"+ev.ID+"?occurrence="+day+"T08:00", "", http.StatusNoContent, nil)
	}
	id := int64(0)
	_, _ = fmt.Sscan(ev.ID, &id)
	skip, err := windowKeys(t.Context(), e.db, []int64{id}, at(t, "2026-03-10T00:00:00Z"), at(t, "2026-03-20T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{minuteKey(civil(t, "2026-03-10T08:00")), minuteKey(civil(t, "2026-03-11T08:00"))}
	if fmt.Sprint(skip[id]) != fmt.Sprint(want) {
		t.Errorf("keys = %v, want %v", skip[id], want)
	}
	// And the window still leaves them out.
	got := e.window(alex, "2026-03-09T00:00:00Z", "2026-03-13T00:00:00Z")
	if len(got) != 2 || got[0].Start.Date != "2026-03-09" || got[1].Start.Date != "2026-03-12" {
		t.Errorf("window = %+v", got)
	}
}
