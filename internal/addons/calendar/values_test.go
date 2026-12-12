package calendar

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/recur"
)

// TestPublishedLimits writes the limits in plain figures: the other tests
// read the constants, so they would follow a changed value without failing.
func TestPublishedLimits(t *testing.T) {
	if MaxEventsPerAccount != 10000 {
		t.Errorf("MaxEventsPerAccount = %d, want 10000", MaxEventsPerAccount)
	}
	if MaxExceptionsPerEvent != 1000 {
		t.Errorf("MaxExceptionsPerEvent = %d, want 1000", MaxExceptionsPerEvent)
	}
	if MaxBytesPerAccount != 32*1024*1024 {
		t.Errorf("MaxBytesPerAccount = %d, want 33554432", MaxBytesPerAccount)
	}
	if maxWindow != 120*24*time.Hour {
		t.Errorf("maxWindow = %v, want 120 days", maxWindow)
	}
	if defaultLimit != 1000 {
		t.Errorf("defaultLimit = %d, want 1000", defaultLimit)
	}
}

// TestWindowCapThroughTheAPI: a window of 120 days is answered, one of 121
// days or more is refused, and so is one that ends before it starts.
func TestWindowCapThroughTheAPI(t *testing.T) {
	e := newEnv(t)
	const from = "2026-01-01T00:00:00Z"
	e.must(alex, http.MethodGet, "/occurrences?from="+from+"&to=2026-05-01T00:00:00Z", "", http.StatusOK, nil)
	e.must(alex, http.MethodGet, "/occurrences?from="+from+"&to=2026-05-02T00:00:00Z", "", http.StatusBadRequest, nil)
	e.must(alex, http.MethodGet, "/occurrences?from="+from+"&to=2027-01-01T00:00:00Z", "", http.StatusBadRequest, nil)
	e.must(alex, http.MethodGet, "/occurrences?from=2026-05-01T00:00:00Z&to="+from, "", http.StatusBadRequest, nil)
}

// TestSkipToLandsBeforeTheWindow: windows that begin during the day, at
// every hour, never lose an occurrence of that day to the skip-ahead (the
// windows of the walk test begin at midnight, where a step too far hides).
func TestSkipToLandsBeforeTheWindow(t *testing.T) {
	cases := []series{
		weekly(t, "2026-01-31T09:00", "2026-01-31T10:00", recur.Monthly),
		weekly(t, "2024-02-29T09:00", "2024-02-29T10:00", recur.Yearly),
		weekly(t, "2026-01-01T09:00", "2026-01-01T10:00", recur.Daily),
		weekly(t, "2026-01-05T09:00", "2026-01-05T10:00", recur.Weekly),
	}
	for _, s := range cases {
		for _, day := range []string{"2026-06-30", "2026-07-01", "2026-07-02", "2026-07-06", "2028-02-29", "2031-02-28", "2032-02-29"} {
			for hour := 0; hour < 24; hour += 2 {
				f := at(t, day+"T00:00:00Z").Add(time.Duration(hour) * time.Hour)
				to := f.AddDate(0, 0, 2)
				var want []string
				for c := s.start; ; c = s.next(c) {
					st, en := s.at(c).moments()
					if !st.Before(to) {
						break
					}
					if meets(st, en, f, to) {
						want = append(want, c.String())
					}
				}
				got := s.expand(f, to, nil, 1000)
				if len(got) != len(want) {
					t.Fatalf("%s from %s: %d occurrences, want %d (%v)", s.repeat, f, len(got), len(want), want)
				}
			}
		}
	}
}

// spy records the arguments of the query that reads the keys of exceptions.
type spy struct {
	querier
	keyArgs [][]any
}

func (s *spy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "occurrence FROM a_calendar_exceptions") {
		s.keyArgs = append(s.keyArgs, args)
	}
	return s.querier.QueryContext(ctx, query, args...)
}

// TestWindowReadsKeysAroundTheWindowOnly: the days it asks for are written
// in plain dates (a window of 10 days, an event of one hour).
func TestWindowReadsKeysAroundTheWindowOnly(t *testing.T) {
	e := newEnv(t)
	e.create(alex, body("Café", "2026-01-01", "08:00", "2026-01-01", "08:30", "Europe/Paris", "daily", ""))
	q := &spy{querier: e.db}
	if _, _, err := window(t.Context(), q, []int64{defaultCal(t, e.db, alex).id}, at(t, "2026-03-10T00:00:00Z"), at(t, "2026-03-20T00:00:00Z"), 100); err != nil {
		t.Fatal(err)
	}
	if len(q.keyArgs) != 1 {
		t.Fatalf("%d reads of the keys, want 1", len(q.keyArgs))
	}
	lo, hi := q.keyArgs[0][1].(string), q.keyArgs[0][2].(string)
	if lo < "2026-03-05" || lo > "2026-03-09" || hi < "2026-03-20" || hi > "2026-03-24" {
		t.Errorf("keys asked from %s to %s, want about 2026-03-07 to 2026-03-23", lo, hi)
	}
}

// TestTextCeilingCountsTheExceptions: the text of an occurrence changed on
// its own is in the 32 MiB, to the byte.
func TestTextCeilingCountsTheExceptions(t *testing.T) {
	e := newEnv(t)
	series := e.create(alex, body("s", "2026-11-02", "08:00", "2026-11-02", "09:00", "Europe/Paris", "weekly", ""))
	e.must(alex, http.MethodPatch, "/events/"+series.ID+"?occurrence=2026-11-09T08:00", `{"title":"abcdefghij"}`, http.StatusOK, nil)
	x := int64(e.countRows(`SELECT sum(text_bytes) FROM a_calendar_exceptions`))
	if x < 10 {
		t.Fatalf("the exception counts %d bytes", x)
	}
	e.seedDaily(alex, 1, 32*1024*1024-1-x)
	if code := e.errorCode(alex, http.MethodPost, "/events", `{"title":"a","start":{"date":"2026-11-20","time":"10:00"},
		"end":{"date":"2026-11-20","time":"11:00"},"tz":"Europe/Paris"}`, http.StatusConflict); code != "calendar_too_much_text" {
		t.Errorf("one byte over, exception included: %q", code)
	}
}

// TestSearchRanksOnlyTheOwnEvents: others' better matches never take the
// place of the caller's (the owner is part of the match, not a filter after
// the ranking and the cut).
func TestSearchRanksOnlyTheOwnEvents(t *testing.T) {
	e := newEnv(t)
	for _, title := range []string{"zebra", "zebra zebra", "zebra zebra zebra"} {
		e.create(camille, `{"title":"`+title+`","start":{"date":"2026-11-24","time":"14:30"},
			"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`)
	}
	e.create(alex, `{"title":"x","description":"zebra","start":{"date":"2026-11-24","time":"14:30"},
		"end":{"date":"2026-11-24","time":"15:00"},"tz":"UTC"}`)
	res, err := e.a.Search(t.Context(), alex, "zebra", 1)
	if err != nil || len(res) != 1 || res[0].Title != "x" {
		t.Fatalf("Search = %+v, %v", res, err)
	}
}
