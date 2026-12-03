package calendar

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The last day is a day on the wall clock, included: a daily series at
// 02:30 in Paris that ends on 29 March 2026, the night that hour is
// skipped, still comes on the 29th (at 01:30Z, the offset of before) and
// never on the 30th.
func TestUntilAcrossTheChangeOfHour(t *testing.T) {
	s := weekly(t, "2026-03-27T02:30", "2026-03-27T03:00", recur.Daily)
	s.until = civil(t, "2026-03-29T00:00")
	got := s.expand(at(t, "2026-03-20T00:00:00Z"), at(t, "2026-04-10T00:00:00Z"), nil, 50)
	var keys []string
	for _, o := range got {
		keys = append(keys, o.key+" "+o.start.UTC().Format("15:04"))
	}
	want := []string{"2026-03-27T02:30 01:30", "2026-03-28T02:30 01:30", "2026-03-29T02:30 01:30"}
	if !slices.Equal(keys, want) {
		t.Fatalf("occurrences = %v, want %v", keys, want)
	}
	if !s.isOccurrence(civil(t, "2026-03-29T02:30")) || s.isOccurrence(civil(t, "2026-03-30T02:30")) {
		t.Fatal("the last day is not the last occurrence")
	}
	// A window wholly after the last day finds nothing, whatever its length.
	if got := s.expand(at(t, "2027-01-01T00:00:00Z"), at(t, "2027-02-01T00:00:00Z"), nil, 50); len(got) != 0 {
		t.Fatalf("after the end = %v", got)
	}
	// A last day before the first is refused; one on the first day is not.
	s.until = civil(t, "2026-03-26T00:00")
	if f, c := checkUntil(s); f != "until" || c != "before_start" {
		t.Fatalf("checkUntil = %q %q", f, c)
	}
	s.until = civil(t, "2026-03-27T00:00")
	if f, _ := checkUntil(s); f != "" {
		t.Fatalf("an end on the first day is refused: %q", f)
	}
}

// Through the API: a weekly meeting at 9:00 in Paris, made to end on
// 12 November with "all" from an occurrence after the change of hour,
// keeps its changed occurrences, shows nothing after the last day, and the
// key of an occurrence past it is not found.
func TestUntilThroughTheAPI(t *testing.T) {
	e := newEnv(t)
	ev := e.create(alex, meeting)
	if ev.Until != nil {
		t.Fatalf("a new series has an end: %v", *ev.Until)
	}
	// This one: the 22nd, before the change, renamed.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-10-22T09:00", `{"title":"Point du 22"}`, http.StatusOK, nil)
	// And the 19 November moved to the 20th.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID+"?occurrence=2026-11-19T09:00",
		`{"start":{"date":"2026-11-20","time":"09:00"},"end":{"date":"2026-11-20","time":"10:00"}}`, http.StatusOK, nil)
	// All, from the occurrence of the 29th (the web app sends the series'
	// own start back, moved by nothing), with a last day.
	var all eventJSON
	e.must(alex, http.MethodPatch, "/events/"+ev.ID,
		`{"title":"Point hebdo","start":{"date":"2026-10-15","time":"09:00"},"end":{"date":"2026-10-15","time":"10:00"},"repeat":"weekly","until":"2026-11-12"}`,
		http.StatusOK, &all)
	if all.Until == nil || *all.Until != "2026-11-12" {
		t.Fatalf("until = %v", all.Until)
	}
	shown := func() []string {
		var out []string
		for _, o := range e.window(alex, "2026-10-10T00:00:00Z", "2026-11-25T00:00:00Z") {
			out = append(out, o.Start.Date+" "+o.Start.Time+" "+o.StartAt[11:16]+" "+o.Title)
		}
		return out
	}
	want := []string{
		"2026-10-15 09:00 07:00 Point hebdo", "2026-10-22 09:00 07:00 Point du 22",
		"2026-10-29 09:00 08:00 Point hebdo", "2026-11-05 09:00 08:00 Point hebdo", "2026-11-12 09:00 08:00 Point hebdo",
	}
	if got := shown(); !slices.Equal(got, want) {
		t.Fatalf("with an end = %v, want %v", got, want)
	}
	e.must(alex, http.MethodGet, "/events/"+ev.ID+"?occurrence=2026-11-12T09:00", "", http.StatusOK, nil)
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		e.must(alex, m, "/events/"+ev.ID+"?occurrence=2026-11-19T09:00", "", http.StatusNotFound, nil)
		e.must(alex, m, "/events/"+ev.ID+"?occurrence=2026-11-26T09:00", "", http.StatusNotFound, nil)
	}
	// The changed occurrences are kept: the end taken away, the 20th shows
	// again, with the fields it was moved with.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"until":""}`, http.StatusOK, &all)
	if all.Until != nil {
		t.Fatalf("until after taking it away = %v", *all.Until)
	}
	if got := shown(); len(got) != 6 || got[5] != "2026-11-20 09:00 08:00 Point d'équipe" {
		t.Fatalf("without an end = %v", got)
	}
	// Search and the events of a node carry it.
	e.must(alex, http.MethodPatch, "/events/"+ev.ID, `{"until":"2026-11-05"}`, http.StatusOK, nil)
	var found struct {
		Events []eventJSON `json:"events"`
	}
	e.must(alex, http.MethodGet, "/search?q=hebdo", "", http.StatusOK, &found)
	if len(found.Events) != 1 || found.Events[0].Until == nil || *found.Events[0].Until != "2026-11-05" {
		t.Fatalf("search = %+v", found.Events)
	}
	if got := shown(); len(got) != 4 {
		t.Fatalf("until the 5th = %v", got)
	}
}

func TestUntilValidation(t *testing.T) {
	e := newEnv(t)
	base := `{"title":"x","start":{"date":"2026-11-24","time":"14:30"},"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"`
	for body, code := range map[string]string{
		base + `,"repeat":"daily","until":"2026-11-23"}`: "before_start",
		base + `,"repeat":"daily","until":"2026-02-30"}`: "invalid",
		base + `,"repeat":"daily","until":"soon"}`:       "invalid",
	} {
		rec := e.do(alex, http.MethodPost, "/events", body)
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"until":"`+code+`"`) {
			t.Errorf("%s = %d %s, want until %s", body, rec.Code, rec.Body, code)
		}
	}
	// An event that does not repeat has no last day.
	once := e.create(alex, base+`,"until":"2026-12-01"}`)
	if once.Until != nil {
		t.Fatalf("a single event kept an end: %v", *once.Until)
	}
	daily := e.create(alex, base+`,"repeat":"daily","until":"2026-11-24"}`)
	if daily.Until == nil || *daily.Until != "2026-11-24" {
		t.Fatalf("an end on the first day = %v", daily.Until)
	}
	// Not for one occurrence.
	if rec := e.do(alex, http.MethodPatch, "/events/"+daily.ID+"?occurrence=2026-11-24T14:30", `{"until":"2026-12-01"}`); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), `"until":"not_for_one"`) {
		t.Fatalf("an end for one = %d %s", rec.Code, rec.Body)
	}
	// Repeating no more takes the end away.
	var none eventJSON
	e.must(alex, http.MethodPatch, "/events/"+daily.ID, `{"repeat":"none"}`, http.StatusOK, &none)
	if none.Until != nil {
		t.Fatalf("no repeat kept an end: %v", *none.Until)
	}
}
