package ical

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// decodeAll reads a file into its components.
func decodeAll(t *testing.T, data string) (*Component, []*Component) {
	t.Helper()
	var out []*Component
	cal, err := Decode(strings.NewReader(data), func(_, c *Component) error {
		out = append(out, c)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return cal, out
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := fs.ReadFile(os.DirFS("testdata"), name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFoldKeepsCharactersAndReadsBack(t *testing.T) {
	for _, value := range []string{
		strings.Repeat("a", 200),
		strings.Repeat("é", 100),               // 2 bytes each: a cut falls inside one
		strings.Repeat("€", 70) + "x",          // 3 bytes each
		"Réunion 🎉 " + strings.Repeat("😀", 40), // 4 bytes each
	} {
		line := "SUMMARY:" + value
		folded := Fold(line)
		for i, l := range strings.Split(strings.TrimSuffix(folded, "\r\n"), "\r\n") {
			if len(l) > 75 {
				t.Errorf("line %d has %d octets", i, len(l))
			}
			if !utf8.ValidString(l) {
				t.Errorf("line %d cuts a character: %q", i, l)
			}
			if i > 0 && l[0] != ' ' {
				t.Errorf("line %d does not start with a space", i)
			}
		}
		_, comps := decodeAll(t, "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n"+folded+"END:VEVENT\r\nEND:VCALENDAR\r\n")
		if got := comps[0].Text("SUMMARY"); got != value {
			t.Errorf("read back %q, want %q", got, value)
		}
	}
	if got := Fold("SHORT:x"); got != "SHORT:x\r\n" {
		t.Errorf("Fold = %q", got)
	}
}

func TestEscapeRoundTrip(t *testing.T) {
	for _, s := range []string{"a,b;c\\d", "line 1\nline 2", "crlf\r\nend", `\n is not a break`, ""} {
		e := Escape(s)
		if strings.ContainsAny(e, "\r\n") {
			t.Errorf("Escape(%q) = %q keeps a line break", s, e)
		}
		want := strings.ReplaceAll(s, "\r\n", "\n")
		if got := Unescape(e); got != want {
			t.Errorf("Unescape(Escape(%q)) = %q", s, got)
		}
	}
	if got := Unescape(`a\Nb\,c\;d\\e`); got != "a\nb,c;d\\e" {
		t.Errorf("Unescape = %q", got)
	}
}

func TestParseLineParams(t *testing.T) {
	p, err := parseLine(`ATTENDEE;CN="Martin, Alex";ROLE=REQ-PARTICIPANT;DELEGATED-TO="a:b","c":mailto:alex@example.com`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "ATTENDEE" || p.Param("CN") != "Martin, Alex" || p.Param("ROLE") != "REQ-PARTICIPANT" ||
		len(p.Params["DELEGATED-TO"]) != 2 || p.Params["DELEGATED-TO"][0] != "a:b" || p.Value != "mailto:alex@example.com" {
		t.Errorf("parsed %+v", p)
	}
	p, err = parseLine(`dtstart;tzid="Romance Standard Time":20261207T090000`)
	if err != nil || p.Name != "DTSTART" || p.Param("TZID") != "Romance Standard Time" {
		t.Errorf("parsed %+v, %v", p, err)
	}
	for _, bad := range []string{"NOVALUE", ":x", "A;B:x", `A;B="x:y`, "A;=x:y", "A B:x"} {
		if _, err := parseLine(bad); err == nil {
			t.Errorf("parseLine(%q) read", bad)
		}
	}
}

func TestWriterParamsAndText(t *testing.T) {
	var b bytes.Buffer
	w := NewWriter(&b)
	w.Begin("VEVENT")
	w.Text("SUMMARY", "Café, thé; et \"lait\"\nfin")
	w.Text("LOCATION", "")
	w.Line("DTSTART", "20261204T090000", Param{"TZID", "Europe/Paris"})
	w.Line("X-ODD", "v", Param{"CN", `Martin, "Alex"`})
	w.End("VEVENT")
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	want := "BEGIN:VEVENT\r\nSUMMARY:Café\\, thé\\; et \"lait\"\\nfin\r\nDTSTART;TZID=Europe/Paris:20261204T090000\r\n" +
		"X-ODD;CN=\"Martin, Alex\":v\r\nEND:VEVENT\r\n"
	if b.String() != want {
		t.Errorf("wrote\n%q\nwant\n%q", b.String(), want)
	}
}

func TestDecodeRefuses(t *testing.T) {
	for name, data := range map[string]string{
		"empty":           "",
		"not ical":        "hello world\n",
		"zip":             "PK\x03\x04\x14\x00",
		"no vcalendar":    "BEGIN:VEVENT\r\nEND:VEVENT\r\n",
		"open":            "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n",
		"crossed":         "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nEND:VCALENDAR\r\n",
		"fold first":      " BEGIN:VCALENDAR\r\n",
		"too long":        "BEGIN:VCALENDAR\r\nX:" + strings.Repeat("a", MaxLine+10) + "\r\nEND:VCALENDAR\r\n",
		"too long folded": "BEGIN:VCALENDAR\r\nX:" + strings.Repeat("a\r\n a", MaxLine) + "\r\nEND:VCALENDAR\r\n",
		"too deep":        strings.Repeat("BEGIN:VCALENDAR\r\n", 1) + strings.Repeat("BEGIN:X\r\n", MaxDepth) + "",
		"prop outside":    "SUMMARY:x\r\nBEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n",
	} {
		_, err := Decode(strings.NewReader(data), func(_, _ *Component) error { return nil })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
	stop := errors.New("stop")
	_, err := Decode(strings.NewReader("BEGIN:VCALENDAR\nBEGIN:VEVENT\nEND:VEVENT\nEND:VCALENDAR\n"),
		func(_, _ *Component) error { return stop })
	if !errors.Is(err, stop) {
		t.Errorf("err = %v, want the callback's", err)
	}
}

func TestDecodeLFAndBOM(t *testing.T) {
	cal, comps := decodeAll(t, "\xEF\xBB\xBFBEGIN:VCALENDAR\nX-WR-TIMEZONE:Europe/Paris\nBEGIN:VTODO\nSUMMARY:a\n b\nEND:VTODO\nEND:VCALENDAR\n")
	if cal.Text("X-WR-TIMEZONE") != "Europe/Paris" || len(comps) != 1 || comps[0].Text("SUMMARY") != "ab" {
		t.Errorf("cal %+v comps %+v", cal, comps)
	}
}

// TestFixtures reads the files as Google Calendar, Apple Calendar,
// Thunderbird and Outlook write them.
func TestFixtures(t *testing.T) {
	t.Run("google", func(t *testing.T) {
		cal, comps := decodeAll(t, fixture(t, "google.ics"))
		if cal.Text("X-WR-TIMEZONE") != "Europe/Paris" || len(comps) != 5 {
			t.Fatalf("%d components", len(comps))
		}
		ev := comps[1]
		if ev.Name != "VEVENT" || ev.Text("SUMMARY") != "Point d'équipe d'Alex" ||
			ev.Text("DESCRIPTION") != "Ordre du jour : budget, planning\nApporter le rapport" ||
			ev.Text("LOCATION") != "Salle Jaune, 2e étage" || !ev.HasChild("VALARM") {
			t.Errorf("event %+v", ev)
		}
		start, _ := ev.Get("DTSTART")
		d, err := ParseDateTime(start)
		if err != nil || d != Local(2026, 12, 3, 9, 0, "Europe/Paris") {
			t.Errorf("DTSTART = %+v, %v", d, err)
		}
		rp, _ := ev.Get("RRULE")
		r, err := ParseRule(rp.Value)
		if err != nil || r.Simple(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) != "WEEKLY" || r.Until == nil ||
			*r.Until != (DateTime{Year: 2026, Month: 12, Day: 31, Hour: 22, Minute: 59, Second: 59, UTC: true}) {
			t.Errorf("rule %+v, %v", r, err)
		}
		ex, _ := ev.Get("EXDATE")
		list, err := ParseDateTimes(ex)
		if err != nil || len(list) != 1 || list[0] != Local(2026, 12, 17, 9, 0, "Europe/Paris") {
			t.Errorf("EXDATE = %+v, %v", list, err)
		}
		moved := comps[2]
		rid, _ := moved.Get("RECURRENCE-ID")
		if d, err := ParseDateTime(rid); err != nil || d != Local(2026, 12, 10, 9, 0, "Europe/Paris") {
			t.Errorf("RECURRENCE-ID = %+v, %v", d, err)
		}
		allDay, _ := comps[3].Get("DTSTART")
		if d, _ := ParseDateTime(allDay); d != Date(2026, 12, 24) {
			t.Errorf("all day = %+v", d)
		}
		lunch := comps[4]
		if !lunch.Has("ATTENDEE") || !strings.HasSuffix(lunch.Text("DESCRIPTION"), "octets pour vérifier le repliement des lignes écrites par Google Agenda.") {
			t.Errorf("lunch %q", lunch.Text("DESCRIPTION"))
		}
		at, _ := lunch.Get("DTSTART")
		if d, _ := ParseDateTime(at); !d.UTC || d.Hour != 13 {
			t.Errorf("UTC start = %+v", d)
		}
	})
	t.Run("apple", func(t *testing.T) {
		_, comps := decodeAll(t, fixture(t, "apple.ics"))
		if len(comps) != 4 || comps[3].Name != "VTODO" {
			t.Fatalf("%d components", len(comps))
		}
		rp, _ := comps[1].Get("RRULE")
		r, _ := ParseRule(rp.Value)
		if r.Simple(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)) != "MONTHLY" || r.Interval != 1 {
			t.Errorf("monthly rule %+v", r)
		}
		rp, _ = comps[2].Get("RRULE")
		if r, _ := ParseRule(rp.Value); r.Count != 5 || r.Freq != "YEARLY" {
			t.Errorf("yearly rule %+v", r)
		}
		due, _ := comps[3].Get("DUE")
		if d, _ := ParseDateTime(due); d != Date(2026, 12, 5) || !comps[3].Has("PRIORITY") {
			t.Errorf("DUE = %+v", d)
		}
	})
	t.Run("thunderbird", func(t *testing.T) {
		_, comps := decodeAll(t, fixture(t, "thunderbird.ics"))
		zones := map[string]*Component{}
		for _, c := range comps {
			if c.Name == "VTIMEZONE" {
				zones[c.Text("TZID")] = c
			}
		}
		start, _ := comps[2].Get("DTSTART")
		loc, ok := ResolveZone(start.Param("TZID"), zones)
		if !ok || loc.String() != "America/New_York" {
			t.Errorf("zone %v %v", loc, ok)
		}
		dur, _ := comps[3].Get("DURATION")
		if d, err := ParseDuration(dur.Value); err != nil || d != (Duration{Clock: 45 * time.Minute}) {
			t.Errorf("DURATION %+v %v", d, err)
		}
		rp, _ := comps[3].Get("RRULE")
		if r, _ := ParseRule(rp.Value); r.Simple(time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)) != "" {
			t.Errorf("every two weeks read as simple")
		}
		done := comps[4]
		if done.Text("STATUS") != "COMPLETED" || !done.Has("COMPLETED") || comps[5].Text("CATEGORIES") != "Maison" ||
			!comps[5].Has("RELATED-TO") {
			t.Errorf("tasks %+v %+v", done, comps[5])
		}
	})
	t.Run("outlook", func(t *testing.T) {
		_, comps := decodeAll(t, fixture(t, "outlook.ics"))
		if len(comps) != 3 {
			t.Fatalf("%d components", len(comps))
		}
		zones := map[string]*Component{comps[0].Text("TZID"): comps[0]}
		start, _ := comps[1].Get("DTSTART")
		loc, ok := ResolveZone(start.Param("TZID"), zones)
		if !ok || loc.String() != "Europe/Paris" {
			t.Errorf("zone %v %v", loc, ok)
		}
		if comps[1].Text("SUMMARY") != "Suivi quotidien" || comps[1].Text("DESCRIPTION") != "Réunion de suivi avec Alex\n" {
			t.Errorf("event %+v", comps[1])
		}
		unknown, _ := comps[2].Get("DTSTART")
		if _, ok := ResolveZone(unknown.Param("TZID"), zones); ok {
			t.Errorf("an unknown zone resolved")
		}
	})
}

func TestResolveZone(t *testing.T) {
	for tzid, want := range map[string]string{
		"Europe/Paris":                            "Europe/Paris",
		"Romance Standard Time":                   "Europe/Paris",
		`"W. Europe Standard Time"`:               "Europe/Berlin",
		"/mozilla.org/20050126_1/Europe/Brussels": "Europe/Brussels",
		"/citadel.org/20190914_1/Asia/Tokyo":      "Asia/Tokyo",
		"UTC":                                     "UTC",
	} {
		loc, ok := ResolveZone(tzid, nil)
		if !ok || loc.String() != want {
			t.Errorf("ResolveZone(%q) = %v %v, want %s", tzid, loc, ok, want)
		}
	}
	for _, tzid := range []string{"", "Local", "Nowhere Standard Time", "/x/UTC"} {
		if _, ok := ResolveZone(tzid, nil); ok {
			t.Errorf("ResolveZone(%q) resolved", tzid)
		}
	}
	for _, name := range windowsNames() {
		if _, ok := loadZone(windowsZones[name]); !ok {
			t.Errorf("%s names %s, unknown to Go", name, windowsZones[name])
		}
	}
}

func TestParseDateTime(t *testing.T) {
	for _, c := range []struct {
		p    Prop
		want DateTime
	}{
		{Prop{Value: "20261204"}, Date(2026, 12, 4)},
		{Prop{Value: "20261204", Params: map[string][]string{"VALUE": {"DATE"}}}, Date(2026, 12, 4)},
		{Prop{Value: "20261204T090000", Params: map[string][]string{"TZID": {"Europe/Paris"}}}, Local(2026, 12, 4, 9, 0, "Europe/Paris")},
		{Prop{Value: "20261204T083015Z", Params: map[string][]string{"TZID": {"Europe/Paris"}}},
			DateTime{Year: 2026, Month: 12, Day: 4, Hour: 8, Minute: 30, Second: 15, UTC: true}},
	} {
		got, err := ParseDateTime(c.p)
		if err != nil || got != c.want {
			t.Errorf("ParseDateTime(%+v) = %+v, %v", c.p, got, err)
		}
		if again, err := parseDateTime(got.Format(), got.DateOnly, got.TZID); err != nil || again != got {
			t.Errorf("Format %q reads back as %+v", got.Format(), again)
		}
	}
	for _, bad := range []string{"", "2026120", "20261304", "20260230", "20261204T2500", "20261204T250000",
		"20261204T090000X", "2026-12-04", "20261204T09000Z"} {
		if _, err := ParseDateTime(Prop{Value: bad}); err == nil {
			t.Errorf("%q read", bad)
		}
	}
	if _, err := ParseDateTime(Prop{Value: "20261204T090000", Params: map[string][]string{"VALUE": {"DATE"}}}); err == nil {
		t.Errorf("a DATE-TIME read as VALUE=DATE")
	}
}

func TestParseDuration(t *testing.T) {
	for v, want := range map[string]Duration{
		"P1D": {Days: 1}, "P2W": {Days: 14}, "PT1H30M": {Clock: 90 * time.Minute}, "-PT15M": {Clock: -15 * time.Minute},
		"P1DT2H": {Days: 1, Clock: 2 * time.Hour}, "-P0DT0H10M0S": {Clock: -10 * time.Minute}, "PT45S": {Clock: 45 * time.Second},
	} {
		if got, err := ParseDuration(v); err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %+v, %v", v, got, err)
		}
	}
	for _, bad := range []string{"", "P", "1D", "PT", "P1H", "PT1D", "P1", "P9999999D"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("%q read", bad)
		}
	}
}

func TestRuleSimple(t *testing.T) {
	thu := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC) // a Thursday
	for _, c := range []struct {
		rule  string
		start time.Time
		want  string
	}{
		{"FREQ=DAILY", thu, "DAILY"},
		{"FREQ=DAILY;INTERVAL=1;COUNT=3", thu, "DAILY"},
		{"FREQ=DAILY;INTERVAL=2", thu, ""},
		{"FREQ=WEEKLY;BYDAY=TH;WKST=MO", thu, "WEEKLY"},
		{"FREQ=WEEKLY;BYDAY=MO", thu, ""},
		{"FREQ=WEEKLY;BYDAY=MO,TH", thu, ""},
		{"FREQ=MONTHLY;BYMONTHDAY=3", thu, "MONTHLY"},
		{"FREQ=MONTHLY;BYDAY=1TH", thu, ""},
		{"FREQ=MONTHLY;BYMONTHDAY=-1", time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC), "MONTHLY"},
		{"FREQ=MONTHLY;BYMONTHDAY=28,29,30;BYSETPOS=-1", time.Date(2026, 4, 30, 0, 0, 0, 0, time.UTC), "MONTHLY"},
		{"FREQ=MONTHLY;BYMONTHDAY=-1", thu, ""},
		{"FREQ=YEARLY;BYMONTH=12;BYMONTHDAY=3", thu, "YEARLY"},
		{"FREQ=YEARLY;BYMONTH=2;BYMONTHDAY=-1", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC), "YEARLY"},
		{"FREQ=YEARLY;BYMONTH=6", thu, ""},
		{"FREQ=HOURLY", thu, ""},
	} {
		r, err := ParseRule(c.rule)
		if err != nil {
			t.Fatalf("%s: %v", c.rule, err)
		}
		if got := r.Simple(c.start); got != c.want {
			t.Errorf("%s from %s = %q, want %q", c.rule, c.start.Format("2006-01-02"), got, c.want)
		}
	}
	// What SimpleRule writes reads back as the same frequency.
	for _, start := range []time.Time{thu, time.Date(2026, 1, 29, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 30, 0, 0, 0, 0, time.UTC), time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC),
		time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)} {
		for _, f := range []string{"DAILY", "WEEKLY", "MONTHLY", "YEARLY"} {
			until := Date(2030, 1, 1)
			r, err := ParseRule(SimpleRule(f, start.Month(), start.Day(), &until))
			if err != nil || r.Simple(start) != f || r.Until == nil || *r.Until != until {
				t.Errorf("%s from %s: %+v %v", f, start.Format("2006-01-02"), r, err)
			}
		}
	}
	for _, bad := range []string{"", "INTERVAL=1", "FREQ=DAILY;COUNT=x", "FREQ=DAILY;UNTIL=2026", "FREQ"} {
		if _, err := ParseRule(bad); err == nil {
			t.Errorf("%q read", bad)
		}
	}
}

func TestWriteZone(t *testing.T) {
	var b bytes.Buffer
	w := NewWriter(&b)
	paris, _ := time.LoadLocation("Europe/Paris")
	WriteZone(w, paris, 2026, 2027)
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"BEGIN:VTIMEZONE\r\nTZID:Europe/Paris\r\nBEGIN:STANDARD\r\nDTSTART:20260101T000000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0100\r\nTZNAME:CET\r\nEND:STANDARD\r\n",
		"BEGIN:DAYLIGHT\r\nDTSTART:20260329T020000\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nTZNAME:CEST\r\nEND:DAYLIGHT\r\n",
		"BEGIN:STANDARD\r\nDTSTART:20261025T030000\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\n",
		"DTSTART:20271031T030000",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if n := strings.Count(out, "BEGIN:DAYLIGHT"); n != 2 {
		t.Errorf("%d DAYLIGHT, want 2", n)
	}
	// It reads back, and a zone without changes has one observance.
	_, comps := decodeAll(t, "BEGIN:VCALENDAR\r\n"+out+"END:VCALENDAR\r\n")
	if len(comps) != 1 || len(comps[0].Children) != 5 {
		t.Errorf("read back %+v", comps)
	}
	b.Reset()
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	WriteZone(w, tokyo, 2026, 2030)
	_ = w.Flush()
	if n := strings.Count(b.String(), "BEGIN:STANDARD"); n != 1 || !strings.Contains(b.String(), "TZOFFSETTO:+0900") {
		t.Errorf("Tokyo:\n%s", b.String())
	}
	if Offset(-(5*3600+30*60)) != "-0530" || Offset(561) != "+000921" {
		t.Errorf("Offset")
	}
}
