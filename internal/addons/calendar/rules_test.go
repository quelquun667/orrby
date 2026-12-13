package calendar

import (
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/recur"
	"github.com/quelquun667/orrby/internal/addonshare"
)

func civil(t *testing.T, s string) recur.Civil {
	t.Helper()
	c, err := recur.ParseStored(s)
	if err != nil {
		t.Fatalf("ParseStored(%q): %v", s, err)
	}
	return c
}

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// weekly is a series every week from start to end (wall clock of Paris).
func weekly(t *testing.T, start, end string, r recur.Repeat) series {
	t.Helper()
	s, e := civil(t, start), civil(t, end)
	return series{times: times{start: s, end: e, tz: "Europe/Paris"}, repeat: r, anchorDay: s.Day, anchorMonth: s.Month}
}

// TestNeed replaces TestMay (May is gone, 1.9.0): what each level refuses,
// None as not found (S2), Read a write as read only, Read and Edit an
// action of the owner as not the owner (S3). Being an administrator is
// no level: addonshare.Decide gives them None on another's calendar.
func TestNeed(t *testing.T) {
	for _, c := range []struct {
		l    addonshare.Level
		a    addonshare.Action
		want error
	}{
		{addonshare.None, addonshare.View, errNotFound},
		{addonshare.None, addonshare.Write, errNotFound},
		{addonshare.None, addonshare.Link, errNotFound},
		{addonshare.Read, addonshare.View, nil},
		{addonshare.Read, addonshare.Arrange, nil},
		{addonshare.Read, addonshare.Write, errReadOnly},
		{addonshare.Read, addonshare.Link, errNotOwner},
		{addonshare.Edit, addonshare.Write, nil},
		{addonshare.Edit, addonshare.Link, errNotOwner},
		{addonshare.Edit, addonshare.Share, errNotOwner},
		{addonshare.Edit, addonshare.Manage, errNotOwner},
		{addonshare.Edit, addonshare.Export, errNotOwner},
		{addonshare.Owner, addonshare.Share, nil},
		{addonshare.Owner, addonshare.Action(99), errNotOwner},
	} {
		if got := need(c.l, c.a); !errors.Is(got, c.want) || (got == nil) != (c.want == nil) {
			t.Errorf("need(%d, %d) = %v, want %v", c.l, c.a, got, c.want)
		}
	}
}

// A weekly meeting at 9:00 in Paris stays at 9:00 on the wall clock when the
// clocks go back (25 October 2026) and forward (29 March 2026): the moment
// moves by an hour, the time people see does not.
func TestWeeklyAcrossClockChanges(t *testing.T) {
	s := weekly(t, "2026-10-15T09:00", "2026-10-15T10:00", recur.Weekly)
	got := s.expand(at(t, "2026-10-20T00:00:00Z"), at(t, "2026-11-03T00:00:00Z"), nil, 10)
	want := []struct{ key, start, end string }{
		{"2026-10-22T09:00", "2026-10-22T07:00:00Z", "2026-10-22T08:00:00Z"},
		{"2026-10-29T09:00", "2026-10-29T08:00:00Z", "2026-10-29T09:00:00Z"},
	}
	if len(got) != len(want) {
		t.Fatalf("expand = %d occurrences, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].key != w.key || !got[i].start.Equal(at(t, w.start)) || !got[i].end.Equal(at(t, w.end)) {
			t.Errorf("occurrence %d = %s %s..%s, want %+v", i, got[i].key, got[i].start, got[i].end, w)
		}
		if got[i].t.start.Clock() != "09:00" || got[i].t.end.Clock() != "10:00" {
			t.Errorf("occurrence %d reads %s..%s on the wall clock", i, got[i].t.start.Clock(), got[i].t.end.Clock())
		}
	}
	s = weekly(t, "2026-03-19T09:00", "2026-03-19T10:00", recur.Weekly)
	spring := s.expand(at(t, "2026-03-24T00:00:00Z"), at(t, "2026-04-03T00:00:00Z"), nil, 10)
	if len(spring) != 2 || !spring[0].start.Equal(at(t, "2026-03-26T08:00:00Z")) ||
		!spring[1].start.Equal(at(t, "2026-04-02T07:00:00Z")) {
		t.Fatalf("spring = %+v", spring)
	}
}

// A day over whole days lasts as long as the wall clock says: 25 hours on
// the day the clocks go back.
func TestAllDayMoments(t *testing.T) {
	tm := times{allDay: true, start: civil(t, "2026-10-25T00:00"), end: civil(t, "2026-10-25T00:00"), tz: "Europe/Paris"}
	start, end := tm.moments()
	if !start.Equal(at(t, "2026-10-24T22:00:00Z")) || end.Sub(start) != 25*time.Hour {
		t.Fatalf("moments = %s, %s", start, end)
	}
	three := times{allDay: true, start: civil(t, "2026-11-20T00:00"), end: civil(t, "2026-11-22T00:00"), tz: "Europe/Paris"}
	if s, e := three.moments(); e.Sub(s) != 72*time.Hour {
		t.Fatalf("three days = %s", e.Sub(s))
	}
}

// skipTo is a shortcut of the walk from the first occurrence: over years,
// the occurrences found from it are those of the walk.
func TestSkipToFollowsTheWalk(t *testing.T) {
	cases := []series{
		weekly(t, "2026-01-31T09:00", "2026-01-31T10:00", recur.Monthly),
		weekly(t, "2024-02-29T00:00", "2024-02-29T00:00", recur.Yearly),
		weekly(t, "2026-01-01T23:30", "2026-01-02T00:30", recur.Daily),
		weekly(t, "2026-01-05T09:00", "2026-01-05T09:00", recur.Weekly),
	}
	for _, s := range cases {
		for _, from := range []string{"2026-06-01T00:00:00Z", "2031-02-27T00:00:00Z", "2032-02-28T12:00:00Z"} {
			f := at(t, from)
			to := f.Add(maxWindow)
			got := s.expand(f, to, nil, 1000)
			// The walk, one occurrence after the other from the first.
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
			if len(got) != len(want) {
				t.Fatalf("%s from %s: %d occurrences, want %d", s.repeat, from, len(got), len(want))
			}
			for i := range want {
				if got[i].key != want[i] {
					t.Fatalf("%s from %s: occurrence %d = %s, want %s", s.repeat, from, i, got[i].key, want[i])
				}
				if !s.isOccurrence(civil(t, want[i])) {
					t.Fatalf("%s: %s is not an occurrence", s.repeat, want[i])
				}
			}
		}
	}
}

func TestIsOccurrence(t *testing.T) {
	s := weekly(t, "2026-10-15T09:00", "2026-10-15T10:00", recur.Weekly)
	for key, want := range map[string]bool{
		"2026-10-15T09:00": true, "2026-10-29T09:00": true, "2030-10-17T09:00": true,
		"2026-10-29T08:00": false, "2026-10-30T09:00": false, "2026-10-08T09:00": false,
	} {
		if got := s.isOccurrence(civil(t, key)); got != want {
			t.Errorf("isOccurrence(%s) = %v", key, got)
		}
	}
	once := weekly(t, "2026-10-15T09:00", "2026-10-15T10:00", recur.Once)
	if !once.isOccurrence(civil(t, "2026-10-15T09:00")) || once.isOccurrence(civil(t, "2026-10-22T09:00")) {
		t.Error("a single event has one occurrence")
	}
}

func TestExpandSkipsAndLimits(t *testing.T) {
	s := weekly(t, "2026-11-02T09:00", "2026-11-02T10:00", recur.Daily)
	from, to := at(t, "2026-11-01T00:00:00Z"), at(t, "2026-11-08T00:00:00Z")
	if got := s.expand(from, to, map[string]bool{"2026-11-03T09:00": true}, 100); len(got) != 5 {
		t.Fatalf("with one left out = %d occurrences", len(got))
	}
	if got := s.expand(from, to, nil, 2); len(got) != 2 {
		t.Fatalf("limit 2 = %d", len(got))
	}
	// An occurrence that started before the window and ends in it shows.
	night := weekly(t, "2026-11-01T23:00", "2026-11-02T02:00", recur.Once)
	if got := night.expand(at(t, "2026-11-02T00:00:00Z"), to, nil, 10); len(got) != 1 {
		t.Fatal("an event across midnight is missing from the next day")
	}
}

func TestKeepsExceptions(t *testing.T) {
	old := weekly(t, "2026-10-15T09:00", "2026-10-15T10:00", recur.Weekly)
	longer := old
	longer.end = civil(t, "2026-10-15T11:00")
	if !keepsExceptions(old, longer) {
		t.Error("a new end drops the changed occurrences")
	}
	for _, changed := range []series{
		weekly(t, "2026-10-15T10:00", "2026-10-15T11:00", recur.Weekly),
		weekly(t, "2026-10-16T09:00", "2026-10-16T10:00", recur.Weekly),
		weekly(t, "2026-10-15T09:00", "2026-10-15T10:00", recur.Daily),
	} {
		if keepsExceptions(old, changed) {
			t.Errorf("a series moved to %s %s keeps its exceptions", changed.start, changed.repeat)
		}
	}
	allDay := old
	allDay.allDay = true
	if keepsExceptions(old, allDay) {
		t.Error("a series turned over whole days keeps its exceptions")
	}
}

func TestCheckTimes(t *testing.T) {
	for _, c := range []struct {
		t           times
		field, code string
	}{
		{times{start: civil(t, "2026-11-20T09:00"), end: civil(t, "2026-11-20T09:00")}, "", ""},
		{times{start: civil(t, "2026-11-20T09:00"), end: civil(t, "2026-11-20T08:59")}, "end", "before_start"},
		{times{start: civil(t, "2026-11-20T09:00"), end: civil(t, "2027-11-23T09:00")}, "end", "too_long"},
		{times{allDay: true, start: civil(t, "2026-11-20T09:00"), end: civil(t, "2026-11-20T00:00")}, "start", "invalid"},
	} {
		if f, code := checkTimes(c.t); f != c.field || code != c.code {
			t.Errorf("checkTimes(%+v) = %s %s, want %s %s", c.t, f, code, c.field, c.code)
		}
	}
}
