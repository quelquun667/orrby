package calendar

import (
	"bytes"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

func stored(t *testing.T, s string) recur.Civil {
	t.Helper()
	c, err := recur.ParseStored(s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mk is an event as the store reads it.
func mk(t *testing.T, id int64, title string, allDay bool, start, end, tz string, rep recur.Repeat, until string) exported {
	t.Helper()
	e := event{id: id, owner: alex, repeat: rep, created: 1764000000000, updated: 1764000001000}
	e.fields = fields{title: title, colour: "teal", times: times{allDay: allDay, start: stored(t, start), end: stored(t, end), tz: tz}}
	if until != "" {
		e.until = stored(t, until+"T00:00")
	}
	e.aDay, e.aMonth = e.start.Day, int(e.start.Month)
	return exported{e: e}
}

func moved(t *testing.T, key, title string, allDay bool, start, end, tz string) exception {
	return exception{occurrence: key, fields: fields{title: title, colour: "blue",
		times: times{allDay: allDay, start: stored(t, start), end: stored(t, end), tz: tz}}, updated: 1764000002000}
}

func cancelled(key string) exception {
	return exception{occurrence: key, cancelled: true, fields: fields{colour: Colours[0]}}
}

// TestICSRoundTrip: what Orrby writes, it reads back as the same events,
// their identifiers, repeats, last days and changed occurrences included.
func TestICSRoundTrip(t *testing.T) {
	one := mk(t, 11, strings.Repeat("é", maxTitle), false, "2026-12-03T09:00", "2026-12-03T10:30", "Europe/Paris", recur.Once, "")
	one.e.place, one.e.description, one.e.colour = "Salle, 2; b", "Ligne 1\nLigne 2; a, b \\ c\n\n", "amber"
	days := mk(t, 12, "Congés", true, "2026-12-24T00:00", "2026-12-25T00:00", "America/New_York", recur.Once, "")
	days.e.colour = "grey"
	weekly := mk(t, 13, "Point d'équipe", false, "2026-11-05T09:00", "2026-11-05T10:00", "Europe/Paris", recur.Weekly, "2026-12-31")
	weekly.xs = []exception{cancelled("2026-11-12T09:00"),
		moved(t, "2026-11-19T09:00", "Déplacé", false, "2026-11-19T14:00", "2026-11-19T15:00", "Asia/Tokyo"),
		cancelled("2027-01-07T09:00")} // past the last day: not written, not compared
	monthly := mk(t, 14, "Loyer", false, "2026-01-31T10:00", "2026-01-31T10:15", "UTC", recur.Monthly, "")
	monthly.e.colour = "violet"
	leap := mk(t, 15, "Anniversaire", true, "2028-02-29T00:00", "2028-02-29T00:00", "Europe/Paris", recur.Yearly, "2040-02-28")
	dst := mk(t, 16, "Nuit", false, "2026-10-24T02:30", "2026-10-24T03:30", "Europe/Paris", recur.Daily, "2026-10-26")
	foreign := mk(t, 17, "Venu d'ailleurs", false, "2026-12-08T10:00", "2026-12-08T11:00", "America/New_York", recur.Once, "")
	foreign.uid = "4f1c2d3e-aaaa@example.com"
	weeklyDays := mk(t, 18, "Marché", true, "2026-11-07T00:00", "2026-11-07T00:00", "Europe/Paris", recur.Weekly, "")
	weeklyDays.xs = []exception{cancelled("2026-11-14T00:00"),
		moved(t, "2026-11-21T00:00", "Marché (dimanche)", true, "2026-11-22T00:00", "2026-11-22T00:00", "Europe/Paris")}
	monthly30 := mk(t, 19, "Le 30", false, "2026-04-30T08:00", "2026-04-30T08:00", "Europe/Paris", recur.Monthly, "")
	list := []exported{one, days, weekly, monthly, leap, dst, foreign, weeklyDays, monthly30}

	var buf bytes.Buffer
	if err := writeICS(&buf, list, time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Orrby//Calendar//EN\r\n",
		"BEGIN:VTIMEZONE\r\nTZID:Europe/Paris\r\n", "BEGIN:VTIMEZONE\r\nTZID:Asia/Tokyo\r\n",
		"UID:11@orrby\r\n", "UID:4f1c2d3e-aaaa@example.com\r\n",
		"DTSTART;TZID=Europe/Paris:20261203T090000\r\n",
		"DTSTART;VALUE=DATE:20261224\r\nDTEND;VALUE=DATE:20261226\r\nX-ORRBY-TZ:America/New_York\r\n",
		"RRULE:FREQ=WEEKLY;UNTIL=20261231T225959Z\r\n",
		"EXDATE;TZID=Europe/Paris:20261112T090000\r\n",
		"RECURRENCE-ID;TZID=Europe/Paris:20261119T090000\r\nDTSTART;TZID=Asia/Tokyo:20261119T140000\r\n",
		"RRULE:FREQ=MONTHLY;BYMONTHDAY=-1\r\n", "RRULE:FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1;UNTIL=20400228\r\n",
		"RRULE:FREQ=MONTHLY;BYMONTHDAY=28,29,30;BYSETPOS=-1\r\n",
		"EXDATE;VALUE=DATE:20261114\r\n", "RECURRENCE-ID;VALUE=DATE:20261121\r\n",
		"COLOR:orange\r\n", "LOCATION:Salle\\, 2\\; b\r\n",
		"END:VCALENDAR\r\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out, "20270107") {
		t.Error("an occurrence past the last day is written")
	}

	file, err := readICS(strings.NewReader(out), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.skipped) != 0 || len(file.items) != len(list) || file.total != len(list) {
		t.Fatalf("read %d, skipped %+v", len(file.items), file.skipped)
	}
	for i, x := range list {
		in := file.items[i]
		if in.uid != identity(x.e, x.uid) {
			t.Errorf("%s: uid %q", x.e.title, in.uid)
		}
		if !sameEvent(x, in) {
			t.Errorf("%s: read back as %+v (repeat %s until %v, %d exceptions), want %+v", x.e.title, in.f, in.repeat,
				in.until, len(in.xs), x.e.fields)
		}
		if len(in.lost) != 0 {
			t.Errorf("%s: lost %v", x.e.title, in.lost)
		}
	}
}

// sameEvent sees a change of each part of an event.
func TestSameEventSeesEachChange(t *testing.T) {
	base := mk(t, 1, "A", false, "2026-11-05T09:00", "2026-11-05T10:00", "Europe/Paris", recur.Weekly, "2026-12-31")
	base.xs = []exception{cancelled("2026-11-12T09:00")}
	read := func() *incoming {
		e := base.e
		return &incoming{f: e.fields, repeat: e.repeat, until: e.until,
			xs: map[string]exception{"2026-11-12T09:00": cancelled("2026-11-12T09:00")}}
	}
	if !sameEvent(base, read()) {
		t.Fatal("the same event differs")
	}
	for name, change := range map[string]func(in *incoming){
		"title":       func(in *incoming) { in.f.title = "B" },
		"description": func(in *incoming) { in.f.description = "x" },
		"colour":      func(in *incoming) { in.f.colour = "red" },
		"start":       func(in *incoming) { in.f.start.Hour = 8 },
		"zone":        func(in *incoming) { in.f.tz = "UTC" },
		"repeat":      func(in *incoming) { in.repeat = recur.Daily },
		"until":       func(in *incoming) { in.until = recur.Civil{} },
		"exception":   func(in *incoming) { delete(in.xs, "2026-11-12T09:00") },
		"moved":       func(in *incoming) { in.xs["2026-11-12T09:00"] = exception{occurrence: "2026-11-12T09:00"} },
		"added":       func(in *incoming) { in.xs["2026-11-19T09:00"] = cancelled("2026-11-19T09:00") },
	} {
		in := read()
		change(in)
		if sameEvent(base, in) {
			t.Errorf("a change of %s is not seen", name)
		}
	}
}

func readFixture(t *testing.T, name string) *icsFile {
	t.Helper()
	f, err := os.DirFS("../../addon/ical/testdata").Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	file, err := readICS(f, 100)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func byTitle(t *testing.T, file *icsFile, title string) *incoming {
	t.Helper()
	for _, in := range file.items {
		if in.f.title == title {
			return in
		}
	}
	t.Fatalf("no %q among %d events", title, len(file.items))
	return nil
}

// TestICSFromOtherApps reads the files of Google Calendar, Apple Calendar,
// Thunderbird and Outlook.
func TestICSFromOtherApps(t *testing.T) {
	g := readFixture(t, "google.ics")
	if len(g.items) != 3 || len(g.skipped) != 0 {
		t.Fatalf("google: %d events, skipped %+v", len(g.items), g.skipped)
	}
	team := byTitle(t, g, "Point d'équipe d'Alex")
	if team.repeat != recur.Weekly || team.until.Date() != "2026-12-31" || team.f.tz != "Europe/Paris" ||
		team.f.place != "Salle Jaune, 2e étage" || !slices.Equal(team.lost, []string{dataport.LostAlarm}) {
		t.Errorf("team %+v", team)
	}
	if x := team.xs["2026-12-17T09:00"]; !x.cancelled {
		t.Errorf("EXDATE not read: %+v", team.xs)
	}
	if x := team.xs["2026-12-10T09:00"]; x.cancelled || x.title != "Point d'équipe d'Alex (décalé)" || x.start.String() != "2026-12-10T11:00" {
		t.Errorf("moved occurrence %+v", x)
	}
	leave := byTitle(t, g, "Congés d'Alex")
	if !leave.f.allDay || leave.f.start.Date() != "2026-12-24" || leave.f.end.Date() != "2026-12-25" || leave.f.tz != "Europe/Paris" {
		t.Errorf("leave %+v", leave.f)
	}
	lunch := byTitle(t, g, "Déjeuner avec Camille")
	if lunch.f.start.String() != "2026-12-15T14:00" || lunch.f.tz != "Europe/Paris" || !slices.Contains(lunch.lost, dataport.LostAttendees) {
		t.Errorf("lunch %+v lost %v", lunch.f, lunch.lost)
	}

	a := readFixture(t, "apple.ics")
	if len(a.items) != 2 {
		t.Fatalf("apple: %d events", len(a.items))
	}
	if lib := byTitle(t, a, "Bibliothèque"); lib.repeat != recur.Monthly || lib.f.start.Day != 31 {
		t.Errorf("library %+v", lib)
	}
	if bday := byTitle(t, a, "Anniversaire d'Alex"); bday.repeat != recur.Yearly || bday.until.Date() != "2031-03-14" || !bday.f.allDay {
		t.Errorf("birthday %+v", bday)
	}

	tb := readFixture(t, "thunderbird.ics")
	if call := byTitle(t, tb, "Appel avec New York"); call.f.tz != "America/New_York" || call.f.start.String() != "2026-12-08T10:00" {
		t.Errorf("call %+v", call.f)
	}
	piano := byTitle(t, tb, "Cours de piano")
	if piano.repeat != recur.Once || !slices.Equal(piano.lost, []string{dataport.LostRepeat}) || piano.f.end.String() != "2026-12-09T18:45" {
		t.Errorf("piano %+v lost %v", piano.f, piano.lost)
	}

	o := readFixture(t, "outlook.ics")
	daily := byTitle(t, o, "Suivi quotidien")
	if daily.f.tz != "Europe/Paris" || daily.repeat != recur.Daily || daily.until.Date() != "2026-12-09" ||
		daily.f.description != "Réunion de suivi avec Alex\n" {
		t.Errorf("daily %+v until %v", daily.f, daily.until)
	}
	if odd := byTitle(t, o, "Fuseau inconnu"); !slices.Equal(odd.lost, []string{dataport.LostTimezone}) || odd.f.tz != "UTC" ||
		odd.f.start.String() != "2026-12-09T09:00" {
		t.Errorf("unknown zone %+v lost %v", odd.f, odd.lost)
	}
}

// TestICSSkips: what cannot become an event is listed, the rest is read.
func TestICSSkips(t *testing.T) {
	n := 0
	ev := func(body string) string {
		n++
		return "BEGIN:VEVENT\r\nUID:u" + strconv.Itoa(n) + "\r\n" + body + "END:VEVENT\r\n"
	}
	data := "BEGIN:VCALENDAR\r\n" +
		ev("SUMMARY:\r\nDTSTART:20261204T090000Z\r\n") +
		ev("SUMMARY:x\r\n") +
		ev("SUMMARY:old\r\nDTSTART:18991204T090000Z\r\n") + // adapted (#68): MinYear is 1900
		ev("SUMMARY:long\r\nDTSTART:20261204\r\nDTEND:20281204\r\n") +
		ev("SUMMARY:big\r\nDTSTART:20261204\r\nDESCRIPTION:"+strings.Repeat("a", MaxDescription+1)+"\r\n") +
		ev("SUMMARY:"+strings.Repeat("t", maxTitle+1)+"\r\nDTSTART:20261204\r\n") +
		ev("SUMMARY:ok\r\nDTSTART:20261204\r\n") +
		"BEGIN:VEVENT\r\nUID:nobody\r\nRECURRENCE-ID:20261204T090000Z\r\nSUMMARY:orphan\r\nDTSTART:20261204T090000Z\r\nEND:VEVENT\r\n" +
		"BEGIN:VTODO\r\nSUMMARY:a task\r\nEND:VTODO\r\n" +
		"END:VCALENDAR\r\n"
	file, err := readICS(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	for _, s := range file.skipped {
		reasons = append(reasons, s.Reason)
	}
	want := []string{"empty", "invalid", "invalid", "invalid", "too_large", "too_large", "invalid"}
	if !slices.Equal(reasons, want) || len(file.items) != 1 || file.items[0].f.title != "ok" {
		t.Errorf("skipped %v, want %v; read %d", reasons, want, len(file.items))
	}
}
