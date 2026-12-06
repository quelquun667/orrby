package calobj

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/ical"
)

const corpusDir = "../ical/testdata/caldav"

// kindOf is the collection a file of the corpus goes to.
func kindOf(name string) string {
	if strings.Contains(name, "todo") || strings.Contains(name, "reminder") {
		return "reminders"
	}
	return "events"
}

// refusedCorpus are the files of the corpus a PUT refuses here, with the
// code; refused-1899.ics is refused by the addon (the date), not here.
var refusedCorpus = map[string]string{
	"refused-method.ics":         "caldav_invalid_object",
	"refused-two-uids.ics":       "caldav_invalid_object",
	"refused-no-master.ics":      "caldav_invalid_object",
	"refused-vevent-in-todo.ics": "caldav_wrong_component",
}

func corpusFiles(t testing.TB) []string {
	m, err := filepath.Glob(filepath.Join(corpusDir, "*.ics"))
	if err != nil || len(m) < 28 {
		t.Fatalf("corpus: %d files, %v", len(m), err)
	}
	return m
}

func refusal(t *testing.T, err error) *Refusal {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("not a refusal: %v", err)
	}
	return r
}

// TestCorpus: every file of the corpus a PUT takes comes back byte for
// byte; the others are refused with their code and precondition.
func TestCorpus(t *testing.T) {
	overrides := map[string]int{"google-weekly-exceptions.ics": 1, "thunderbird-todo-done-occurrence.ics": 1}
	for _, path := range corpusFiles(t) {
		name := filepath.Base(path)
		body, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test corpus
		if err != nil {
			t.Fatal(err)
		}
		res, err := Parse(context.Background(), body, kindOf(name))
		if code, refused := refusedCorpus[name]; refused {
			if r := refusal(t, err); r.Code != code || r.Status != 403 || !strings.HasPrefix(r.Element, "{urn:ietf:params:xml:ns:caldav}") {
				t.Errorf("%s: %+v, want %s", name, r, code)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !bytes.Equal(res.Encode(), body) {
			t.Errorf("%s: not the same bytes", name)
		}
		if res.Master == nil || res.UID == "" || len(res.Overrides) != overrides[name] || res.UID != res.Master.Text("UID") {
			t.Errorf("%s: master %v, uid %q, %d overrides", name, res.Master != nil, res.UID, len(res.Overrides))
		}
	}
	// The mixed file is refused by both collections.
	body, _ := os.ReadFile(filepath.Join(corpusDir, "refused-vevent-in-todo.ics"))
	if _, err := Parse(context.Background(), body, "events"); refusal(t, err).Code != "caldav_wrong_component" {
		t.Errorf("VTODO in events: %v", err)
	}
}

func event(uid, extra string) string {
	return "BEGIN:VEVENT\r\nUID:" + uid + "\r\nDTSTAMP:20260301T100000Z\r\nDTSTART:20260401T100000Z\r\n" + extra + "END:VEVENT\r\n"
}

func calendar(parts ...string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Test//EN\r\n" + strings.Join(parts, "") + "END:VCALENDAR\r\n")
}

func overridesOf(n int) string {
	var b strings.Builder
	start := time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC)
	for i := range n {
		b.WriteString(event("u", "RECURRENCE-ID:"+start.AddDate(0, 0, i+1).Format("20060102T150405Z")+"\r\n"))
	}
	return b.String()
}

func zonesOf(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "BEGIN:VTIMEZONE\r\nTZID:Z%d\r\nBEGIN:STANDARD\r\nDTSTART:19700101T000000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n", i)
	}
	return b.String()
}

func TestParseRefusals(t *testing.T) {
	big := calendar(event("u", "DESCRIPTION:"+strings.Repeat("a", 70)+"\r\n "+strings.Repeat("b", MaxResource)+"\r\n"))
	for _, c := range []struct {
		name, kind string
		body       []byte
		status     int
		code       string
	}{
		{"too large", "events", big, 413, "caldav_resource_too_large"},
		{"not utf-8", "events", calendar(event("u", "SUMMARY:\xff\xfe\r\n")), 403, "caldav_invalid_data"},
		{"not ical", "events", []byte("hello"), 403, "caldav_invalid_data"},
		{"broken", "events", []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nEND:VCALENDAR\r\n"), 403, "caldav_invalid_data"},
		{"two calendars", "events", append(calendar(event("u", "")), calendar(event("u", ""))...), 403, "caldav_invalid_object"},
		{"METHOD", "events", calendar("METHOD:PUBLISH\r\n", event("u", "")), 403, "caldav_invalid_object"},
		{"no UID", "events", calendar("BEGIN:VEVENT\r\nDTSTART:20260401T100000Z\r\nEND:VEVENT\r\n"), 403, "caldav_invalid_object"},
		{"empty UID", "events", calendar(event("", "")), 403, "caldav_invalid_object"},
		{"two UID lines", "events", calendar(event("u", "UID:u\r\n")), 403, "caldav_invalid_object"},
		{"UID of 256 bytes", "events", calendar(event(strings.Repeat("u", 256), "")), 403, "caldav_invalid_object"},
		{"two UIDs", "events", calendar(event("a", ""), event("b", "")), 403, "caldav_invalid_object"},
		{"two masters", "events", calendar(event("u", ""), event("u", "")), 403, "caldav_invalid_object"},
		{"no master", "events", calendar(overridesOf(1)), 403, "caldav_invalid_object"},
		{"nothing", "events", calendar(zonesOf(1)), 403, "caldav_invalid_object"},
		{"one date twice", "events", calendar(event("u", ""), overridesOf(1), overridesOf(1)), 403, "caldav_invalid_object"},
		{"1001 overrides", "events", calendar(event("u", ""), overridesOf(MaxOverrides+1)), 403, "caldav_invalid_object"},
		{"21 zones", "events", calendar(zonesOf(MaxZones+1), event("u", "")), 403, "caldav_invalid_object"},
		{"past the reader", "events", calendar(event("u", ""), strings.Repeat("BEGIN:X-A\r\nEND:X-A\r\n", ical.MaxChildren)), 403, "caldav_invalid_object"},
		{"VTODO in events", "events", calendar("BEGIN:VTODO\r\nUID:u\r\nEND:VTODO\r\n"), 403, "caldav_wrong_component"},
		{"VJOURNAL in events", "events", calendar(event("u", ""), "BEGIN:VJOURNAL\r\nUID:u\r\nEND:VJOURNAL\r\n"), 403, "caldav_wrong_component"},
		{"VEVENT in reminders", "reminders", calendar(event("u", "")), 403, "caldav_wrong_component"},
		{"VFREEBUSY in reminders", "reminders", calendar("BEGIN:VFREEBUSY\r\nUID:u\r\nEND:VFREEBUSY\r\n"), 403, "caldav_wrong_component"},
	} {
		_, err := Parse(context.Background(), c.body, c.kind)
		if r := refusal(t, err); r.Status != c.status || r.Code != c.code {
			t.Errorf("%s: %+v, want %d %s", c.name, r, c.status, c.code)
		}
	}
	for name, body := range map[string][]byte{
		"1000 overrides and 20 zones": calendar(zonesOf(MaxZones), event("u", ""), overridesOf(MaxOverrides)),
		"an X- component":             calendar(event("u", ""), "BEGIN:X-ORRBY-THING\r\nX-A:1\r\nEND:X-ORRBY-THING\r\n"),
		"a fold inside a character":   calendar(event("u", "SUMMARY:caf\xc3\r\n \xa9\r\n")),
	} {
		res, err := Parse(context.Background(), body, "events")
		if err != nil || !bytes.Equal(res.Encode(), body) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Parse(context.Background(), calendar(event("u", "")), "notes"); err == nil {
		t.Error("an unknown collection")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Parse(ctx, calendar(event("u", ""), overridesOf(MaxOverrides)), "events"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// TestSplit: an export of Google (METHOD:PUBLISH), an occurrence changed
// far from its event, a task left out, an event without UID alone.
func TestSplit(t *testing.T) {
	file := "BEGIN:VCALENDAR\r\nPRODID:-//Google Inc//Google Calendar 70.9054//EN\r\nVERSION:2.0\r\nMETHOD:PUBLISH\r\nX-WR-TIMEZONE:Europe/Paris\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Europe/Paris\r\nBEGIN:STANDARD\r\nDTSTART:19701025T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:America/New_York\r\nBEGIN:STANDARD\r\nDTSTART:19701101T020000\r\nTZOFFSETFROM:-0400\r\nTZOFFSETTO:-0500\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VEVENT\r\nUID:a\r\nDTSTART;TZID=Europe/Paris:20260107T140000\r\nRRULE:FREQ=WEEKLY\r\nEND:VEVENT\r\n" +
		"BEGIN:VTODO\r\nUID:t\r\nEND:VTODO\r\n" +
		"BEGIN:VEVENT\r\nUID:b\r\nDTSTART:20260108T100000Z\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:a\r\nRECURRENCE-ID;TZID=Europe/Paris:20260114T140000\r\nDTSTART;TZID=America/New_York:20260115T090000\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nDTSTART:20260109T100000Z\r\nSUMMARY:no uid\r\nEND:VEVENT\r\n" +
		"END:VCALENDAR\r\n"
	var got []*Resource
	if err := Split(context.Background(), strings.NewReader(file), "events", func(r *Resource) error {
		got = append(got, r)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].UID != "a" || got[1].UID != "b" || got[2].UID != "" {
		t.Fatalf("%d resources", len(got))
	}
	a := string(got[0].Encode())
	want := "BEGIN:VCALENDAR\r\nPRODID:-//Google Inc//Google Calendar 70.9054//EN\r\nVERSION:2.0\r\nX-WR-TIMEZONE:Europe/Paris\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Europe/Paris\r\nBEGIN:STANDARD\r\nDTSTART:19701025T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:America/New_York\r\nBEGIN:STANDARD\r\nDTSTART:19701101T020000\r\nTZOFFSETFROM:-0400\r\nTZOFFSETTO:-0500\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VEVENT\r\nUID:a\r\nDTSTART;TZID=Europe/Paris:20260107T140000\r\nRRULE:FREQ=WEEKLY\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nUID:a\r\nRECURRENCE-ID;TZID=Europe/Paris:20260114T140000\r\nDTSTART;TZID=America/New_York:20260115T090000\r\nEND:VEVENT\r\n" +
		"END:VCALENDAR\r\n"
	if a != want {
		t.Errorf("resource a:\n%s\nwant\n%s", a, want)
	}
	// Through the path of a PUT: a and b pass, the event without UID not.
	for i, r := range got {
		res, err := Parse(context.Background(), r.Encode(), "events")
		switch {
		case i < 2 && err != nil:
			t.Errorf("%s: %v", r.UID, err)
		case i < 2 && len(res.Overrides) != len(r.Overrides):
			t.Errorf("%s: overrides %d, %d", r.UID, len(res.Overrides), len(r.Overrides))
		case i == 2 && err == nil:
			t.Error("an event without UID taken")
		}
	}
	if !strings.Contains(string(got[1].Encode()), "BEGIN:VEVENT\r\nUID:b\r\n") || strings.Contains(string(got[1].Encode()), "VTIMEZONE") {
		t.Errorf("resource b: %s", got[1].Encode())
	}
	// The files of the older corpus split and pass through Parse.
	for _, path := range []string{"apple.ics", "google.ics", "outlook.ics", "thunderbird.ics"} {
		f, err := os.Open(filepath.Join("../ical/testdata", path)) //nolint:gosec // G304: a file of the test corpus
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		err = Split(context.Background(), f, "events", func(r *Resource) error {
			n++
			if _, err := Parse(context.Background(), r.Encode(), "events"); err != nil {
				t.Errorf("%s %s: %v", path, r.UID, err)
			}
			return nil
		})
		_ = f.Close()
		if err != nil || n == 0 {
			t.Errorf("%s: %d resources, %v", path, n, err)
		}
	}
	stop := errors.New("stop")
	if err := Split(context.Background(), strings.NewReader(file), "events", func(*Resource) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("an error of fn: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Split(ctx, strings.NewReader(file), "events", func(*Resource) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestHrefs(t *testing.T) {
	for name, ok := range map[string]bool{
		"abc.ics": true, "Événement 1.ics": true, "a": true, "no-extension": true, "a b%2F": true,
		"": false, ".": false, "..": false, "a/b.ics": false, `a\b.ics`: false, "a\x00b": false,
		"a\nb": false, "a\u0085b": false, "\xff.ics": false, strings.Repeat("a", 255): true, strings.Repeat("a", 256): false,
	} {
		if ValidHref(name) != ok {
			t.Errorf("ValidHref(%q) = %v", name, !ok)
		}
	}
	for _, c := range []struct {
		uid  string
		want string
	}{
		{"12@orrby", "12@orrby.ics"},
		{"5B1C3F0E-8D2A-4E7B-9C61-2F3A4B5C6D7E", "5B1C3F0E-8D2A-4E7B-9C61-2F3A4B5C6D7E.ics"},
		{"7kq3m2p9@google.com", "7kq3m2p9@google.com.ics"},
		{"a~b_c", "a~b_c.ics"},
		{"a b", "orrby-7.ics"},
		{"a/b", "orrby-7.ics"},
		{"é", "orrby-7.ics"},
		{"", "orrby-7.ics"},
		{strings.Repeat("a", 200), strings.Repeat("a", 200) + ".ics"},
		{strings.Repeat("a", 201), "orrby-7.ics"},
	} {
		if got := DefaultHref(c.uid, 7); got != c.want || !ValidHref(got) {
			t.Errorf("DefaultHref(%q) = %q, want %q", c.uid, got, c.want)
		}
	}
}

func TestTokens(t *testing.T) {
	tok := Token("events", "0a1b2c3d", "deadbeef", 42)
	if tok != "urn:orrby:sync:events:0a1b2c3d.deadbeef:42" {
		t.Fatalf("token %q", tok)
	}
	if k, g, e, n, ok := ParseToken(tok); !ok || k != "events" || g != "0a1b2c3d" || e != "deadbeef" || n != 42 {
		t.Errorf("ParseToken: %v %v %v %v %v", k, g, e, n, ok)
	}
	if ETag("0a1b2c3d", "deadbeef", 7) != `"0a1b2c3d.deadbeef.7"` {
		t.Errorf("ETag %s", ETag("0a1b2c3d", "deadbeef", 7))
	}
	for _, c := range []struct {
		name, tok string
		want      bool
	}{
		{"same", tok, true},
		{"the floor", Token("events", "0a1b2c3d", "deadbeef", 10), true},
		{"now", Token("events", "0a1b2c3d", "deadbeef", 50), true},
		{"another collection", Token("reminders", "0a1b2c3d", "deadbeef", 42), false},
		{"another generation (a restore)", Token("events", "ffffffff", "deadbeef", 42), false},
		{"another epoch (an erase)", Token("events", "0a1b2c3d", "00000000", 42), false},
		{"under the floor", Token("events", "0a1b2c3d", "deadbeef", 9), false},
		{"from the future", Token("events", "0a1b2c3d", "deadbeef", 51), false},
		{"leading zero", "urn:orrby:sync:events:0a1b2c3d.deadbeef:042", false},
		{"sign", "urn:orrby:sync:events:0a1b2c3d.deadbeef:+42", false},
		{"short gen", "urn:orrby:sync:events:0a1b2c3.deadbeef:42", false},
		{"not hex", "urn:orrby:sync:events:0a1b2c3g.deadbeef:42", false},
		{"other prefix", "http://example.com/sync/42", false},
		{"empty", "", false},
		{"too long", tok + strings.Repeat("0", 120), false},
		{"extra part", tok + ":1", false},
	} {
		if n, ok := TokenValid(c.tok, "events", "0a1b2c3d", "deadbeef", 10, 50); ok != c.want || ok && n < 10 {
			t.Errorf("%s: %v %v", c.name, n, ok)
		}
	}
}

func TestConditions(t *testing.T) {
	cur := `"g.e.3"`
	for _, c := range []struct {
		name        string
		current     string
		ifMatch     []string
		ifNoneMatch bool
		want        bool
	}{
		{"none", cur, nil, false, true},
		{"none, absent", "", nil, false, true},
		{"If-None-Match: * on an absent", "", nil, true, true},
		{"If-None-Match: * on one that exists", cur, nil, true, false},
		{"If-Match equal", cur, []string{cur}, false, true},
		{"If-Match in a list", cur, []string{`"x"`, " " + cur + " "}, false, true},
		{"If-Match other", cur, []string{`"g.e.2"`}, false, false},
		{"If-Match weak", cur, []string{`W/"g.e.3"`}, false, false},
		{"If-Match: * on one that exists", cur, []string{"*"}, false, true},
		{"If-Match: * on an absent", "", []string{"*"}, false, false},
		{"If-Match on an absent", "", []string{cur}, false, false},
		{"If-Match empty", cur, []string{}, false, false},
		{"both", cur, []string{cur}, true, false},
	} {
		if got := Conditions(c.current, c.ifMatch, c.ifNoneMatch); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestGonePurge(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	limit := now.Add(-GoneKeep)
	for _, c := range []struct {
		name   string
		count  int
		oldest time.Time
		before time.Time
		keep   int
	}{
		{"none", 0, time.Time{}, time.Time{}, 0},
		{"young", 5, now.AddDate(0, 0, -10), time.Time{}, 5},
		{"91 days", 5, now.AddDate(0, 0, -91), limit, 5},
		{"90 days exactly", 5, limit, time.Time{}, 5},
		{"too many", GoneMax + 300, now.AddDate(0, 0, -1), time.Time{}, GoneMax},
		{"both", GoneMax + 1, now.AddDate(-1, 0, 0), limit, GoneMax},
	} {
		before, keep := GonePurge(now, c.count, c.oldest)
		if !before.Equal(c.before) || keep != c.keep {
			t.Errorf("%s: %v %d, want %v %d", c.name, before, keep, c.before, c.keep)
		}
	}
}

func at(h, m int) time.Time { return time.Date(2026, 4, 1, h, m, 0, 0, time.UTC) }

func rng(a, b time.Time) SyncRange { return SyncRange{Start: a, End: b} }

// TestEventMeets: the VEVENT table of RFC 4791, 9.9.
func TestEventMeets(t *testing.T) {
	day := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name       string
		start, end time.Time
		r          SyncRange
		want       bool
	}{
		// DTEND (or DURATION > 0): start < DTEND and end > DTSTART.
		{"within", at(10, 0), at(11, 0), rng(at(10, 30), at(10, 45)), true},
		{"ends as it starts", at(10, 0), at(11, 0), rng(at(11, 0), at(12, 0)), false},
		{"starts as it ends", at(10, 0), at(11, 0), rng(at(9, 0), at(10, 0)), false},
		{"overlaps", at(10, 0), at(11, 0), rng(at(10, 59), at(12, 0)), true},
		{"open start", at(10, 0), at(11, 0), rng(time.Time{}, at(10, 1)), true},
		{"open end", at(10, 0), at(11, 0), rng(at(10, 59), time.Time{}), true},
		{"open both", at(10, 0), at(11, 0), SyncRange{}, true},
		// DATE-TIME without end: start <= DTSTART and end > DTSTART.
		{"instant at the start", at(10, 0), at(10, 0), rng(at(10, 0), at(11, 0)), true},
		{"instant at the end", at(10, 0), at(10, 0), rng(at(9, 0), at(10, 0)), false},
		// DATE without end: DTSTART + P1D.
		{"whole day", day, day.AddDate(0, 0, 1), rng(at(23, 0), at(23, 30)), true},
		{"whole day, next day", day, day.AddDate(0, 0, 1), rng(day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)), false},
	} {
		if got := EventMeets(c.start, c.end, c.r); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// TestTodoMeets: the VTODO table of RFC 4791, 9.9, each line with a range
// that meets and one that does not; tasks without date included.
func TestTodoMeets(t *testing.T) {
	p := func(t time.Time) *time.Time { return &t }
	for _, c := range []struct {
		name string
		todo TodoTimes
		yes  SyncRange
		no   SyncRange
	}{
		{"DTSTART DURATION", TodoTimes{Start: p(at(10, 0)), Duration: time.Hour}, rng(at(11, 0), at(12, 0)), rng(at(11, 1), at(12, 0))},
		{"DTSTART DUE", TodoTimes{Start: p(at(10, 0)), Due: p(at(12, 0))}, rng(at(11, 0), at(11, 30)), rng(at(12, 0), at(13, 0))},
		{"DTSTART", TodoTimes{Start: p(at(10, 0))}, rng(at(10, 0), at(10, 1)), rng(at(9, 0), at(10, 0))},
		{"DUE", TodoTimes{Due: p(at(12, 0))}, rng(at(11, 0), at(12, 0)), rng(at(12, 0), at(13, 0))},
		{"COMPLETED CREATED", TodoTimes{Completed: p(at(12, 0)), Created: p(at(8, 0))}, rng(at(7, 0), at(8, 0)), rng(at(12, 1), at(13, 0))},
		{"COMPLETED", TodoTimes{Completed: p(at(12, 0))}, rng(at(12, 0), at(12, 0)), rng(at(12, 1), at(13, 0))},
		{"CREATED", TodoTimes{Created: p(at(8, 0))}, rng(at(7, 0), at(8, 1)), rng(at(7, 0), at(8, 0))},
		{"DURATION without DTSTART", TodoTimes{Due: p(at(12, 0)), Duration: time.Hour}, rng(at(11, 0), at(12, 0)), rng(at(12, 0), at(13, 0))},
	} {
		if !TodoMeets(c.todo, c.yes) {
			t.Errorf("%s: misses %v", c.name, c.yes)
		}
		if TodoMeets(c.todo, c.no) {
			t.Errorf("%s: meets %v", c.name, c.no)
		}
	}
	if !TodoMeets(TodoTimes{}, rng(at(1, 0), at(2, 0))) {
		t.Error("a task without any date meets every range")
	}
}

// FuzzParse: Parse never panics, and what it takes comes back byte for
// byte and reads again.
func FuzzParse(f *testing.F) {
	for _, path := range corpusFiles(f) {
		b, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test corpus
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b, kindOf(filepath.Base(path)) == "reminders")
	}
	f.Fuzz(func(t *testing.T, body []byte, todo bool) {
		kind := "events"
		if todo {
			kind = "reminders"
		}
		res, err := Parse(context.Background(), body, kind)
		if err != nil {
			var r *Refusal
			if !errors.As(err, &r) {
				t.Fatalf("not a refusal: %v", err)
			}
			return
		}
		out := res.Encode()
		if !bytes.Equal(out, body) {
			t.Fatalf("not the same bytes:\n%q\n%q", body, out)
		}
		if _, err := Parse(context.Background(), out, kind); err != nil {
			t.Fatalf("does not read again: %v", err)
		}
	})
}
