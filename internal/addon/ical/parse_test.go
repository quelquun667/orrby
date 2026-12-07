package ical

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	// The zones must load where the system has none, as in the image.
	_ "time/tzdata"
)

// corpus lists the .ics files of testdata and testdata/caldav.
func corpus(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, pattern := range []string{"testdata/*.ics", "testdata/caldav/*.ics"} {
		m, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, m...)
	}
	if len(out) < 30 {
		t.Fatalf("corpus of %d files", len(out))
	}
	return out
}

func parseFile(t *testing.T, path string) (*Component, []byte) {
	t.Helper()
	b, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test corpus
	if err != nil {
		t.Fatal(err)
	}
	cal, err := Parse(context.Background(), bytes.NewReader(b))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return cal, b
}

func encode(t *testing.T, cal *Component) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Encode(&b, cal); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestParseEncodeCorpus: every file of the corpus comes back byte for
// byte: folds (at 74 or 75 octets, by a space or a tab, inside a UTF-8
// character), escapes, quoted parameters, unknown properties, LF line
// ends, a byte order mark, empty lines and a last line without its end.
func TestParseEncodeCorpus(t *testing.T) {
	for _, path := range corpus(t) {
		cal, in := parseFile(t, path)
		if out := encode(t, cal); !bytes.Equal(out, in) {
			t.Errorf("%s: not the same bytes\n got %q\nwant %q", path, out, in)
		}
	}
}

// TestEncodeChangedLine: a line changed by the code is written folded, its
// parameters in the order read and quoted when they must be; the others
// stay as read, in their place.
func TestEncodeChangedLine(t *testing.T) {
	cal, in := parseFile(t, "testdata/caldav/params-quoted.ics")
	ev := cal.Children[0]
	for i, p := range ev.Props {
		switch p.Name {
		case "SUMMARY":
			ev.Props[i].Value, ev.Props[i].Raw = Escape("Bilan, version 2"), ""
		case "ATTENDEE", "ORGANIZER", "X-CUSTOM-PROP":
			ev.Props[i].Raw = ""
		}
	}
	ev.Props = append(ev.Props, Prop{Name: "X-ORRBY-NOTE", Value: strings.Repeat("é", 50),
		Params: map[string][]string{"Z": {"1"}, "A": {"x;y"}}})
	out := string(encode(t, cal))
	for _, want := range []string{
		"SUMMARY:Bilan\\, version 2\r\n",
		"ATTENDEE;CN=\"Martin, Alex\";X-NUM-GUESTS=0;PARTSTAT=TENTATIVE:mailto:alex@ex\r\n ample.com\r\n",
		"ORGANIZER;CN=\"Dupont: Sam\";SENT-BY=\"mailto:assistant@example.com\":mailto:sa\r\n m@example.com\r\n",
		"X-CUSTOM-PROP;X-PARAM=\"a:b;c\";OTHER=plain:value with : colon\r\n",
		"CATEGORIES:Travail,\r\n\tBilan\r\n", // untouched: the tab fold stays
		"X-ORRBY-NOTE;A=\"x;y\";Z=1:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	for _, l := range strings.Split(out, "\r\n") {
		if len(l) > 75 {
			t.Errorf("a line of %d octets: %q", len(l), l)
		}
	}
	// Only the changed lines differ.
	inLines, outLines := strings.Split(string(in), "\r\n"), strings.Split(out, "\r\n")
	kept := 0
	for _, l := range inLines {
		if slices.Contains(outLines, l) {
			kept++
		}
	}
	if kept < len(inLines)-6 {
		t.Errorf("%d of %d lines kept", kept, len(inLines))
	}
}

// TestEncodePlaces: a property read after a child is written after it; a
// component built by the code is written with CRLF.
func TestEncodePlaces(t *testing.T) {
	in := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nUID:a\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nEND:VALARM\r\nX-AFTER:1\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
	cal, err := Parse(context.Background(), strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(encode(t, cal)); got != in {
		t.Fatalf("got %q", got)
	}
	ev := cal.Children[0]
	ev.Props = slices.DeleteFunc(ev.Props, func(p Prop) bool { return p.Name == "UID" })
	cal.Children = append(cal.Children, &Component{Name: "VTODO", Props: []Prop{{Name: "UID", Value: "b"}}})
	want := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VEVENT\r\nBEGIN:VALARM\r\nACTION:DISPLAY\r\nEND:VALARM\r\nX-AFTER:1\r\nEND:VEVENT\r\nBEGIN:VTODO\r\nUID:b\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	if got := string(encode(t, cal)); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// The last line read without its end gets one when more follows.
	cal, err = Parse(context.Background(), strings.NewReader("BEGIN:VCALENDAR\nX-A:1\nEND:VCALENDAR"))
	if err != nil {
		t.Fatal(err)
	}
	cal.end = ""
	cal.Props = append(cal.Props, Prop{Name: "X-B", Value: "2"})
	if got := string(encode(t, cal)); got != "BEGIN:VCALENDAR\nX-A:1\nX-B:2\r\nEND:VCALENDAR\r\n" {
		t.Errorf("got %q", got)
	}
}

func TestParseRefuses(t *testing.T) {
	ev := "BEGIN:VEVENT\r\nUID:a\r\nEND:VEVENT\r\n"
	many := "BEGIN:VCALENDAR\r\n" + strings.Repeat(ev, MaxChildren+1) + "END:VCALENDAR\r\n"
	for name, in := range map[string]string{
		"empty":           "",
		"not ical":        "hello\r\n",
		"two calendars":   "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\nBEGIN:VCALENDAR\r\nEND:VCALENDAR\r\n",
		"after the end":   "BEGIN:VCALENDAR\r\nEND:VCALENDAR\r\nX-A:1\r\n",
		"no end":          "BEGIN:VCALENDAR\r\n" + ev,
		"wrong end":       "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nEND:VTODO\r\nEND:VCALENDAR\r\n",
		"not a calendar":  ev,
		"too many":        many,
		"too deep":        "BEGIN:VCALENDAR\r\n" + strings.Repeat("BEGIN:X\r\n", MaxDepth) + strings.Repeat("END:X\r\n", MaxDepth) + "END:VCALENDAR\r\n",
		"long line":       "BEGIN:VCALENDAR\r\nX-A:" + strings.Repeat("a", MaxLine) + "\r\nEND:VCALENDAR\r\n",
		"too many params": "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nX-A" + strings.Repeat(";P=1", MaxParams+1) + ":v\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n",
		"too large":       "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n" + strings.Repeat("X-A:"+strings.Repeat("a", 1000)+"\r\n", MaxComponent/1000+1) + "END:VEVENT\r\nEND:VCALENDAR\r\n",
		"blank lines":     "BEGIN:VCALENDAR\r\nX-A:1\r\n" + strings.Repeat("\r\n", maxRaw) + "END:VCALENDAR\r\n",
	} {
		if _, err := Parse(context.Background(), strings.NewReader(in)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
	if _, err := Parse(context.Background(), strings.NewReader("BEGIN:VCALENDAR\r\n"+strings.Repeat(ev, MaxChildren)+"END:VCALENDAR\r\n")); err != nil {
		t.Errorf("%d components: %v", MaxChildren, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Parse(ctx, strings.NewReader(many)); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

// TestDecodeKeepsRaw: an import read by Decode keeps the lines as read too.
func TestDecodeKeepsRaw(t *testing.T) {
	b, err := os.ReadFile("testdata/caldav/google-weekly-exceptions.ics")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if _, err := Decode(bytes.NewReader(b), func(_, c *Component) error {
		return Encode(&got, c)
	}); err != nil {
		t.Fatal(err)
	}
	inner := string(b)
	inner = inner[strings.Index(inner, "BEGIN:VTIMEZONE"):strings.LastIndex(inner, "END:VCALENDAR")]
	if got.String() != inner {
		t.Errorf("Decode then Encode:\n got %q\nwant %q", got.String(), inner)
	}
}

func vtimezone(t *testing.T, path string) *Component {
	t.Helper()
	cal, _ := parseFile(t, path)
	for _, c := range cal.Children {
		if c.Name == "VTIMEZONE" {
			return c
		}
	}
	t.Fatalf("%s: no VTIMEZONE", path)
	return nil
}

func sameClocks(a, b *time.Location, year int) bool {
	x, y := goClocks(a, year), goClocks(b, year)
	return x.start == y.start && slices.Equal(x.changes, y.changes)
}

func TestMatchZone(t *testing.T) {
	paris, _ := time.LoadLocation("Europe/Paris")
	newYork, _ := time.LoadLocation("America/New_York")
	sydney, _ := time.LoadLocation("Australia/Sydney")
	kolkata, _ := time.LoadLocation("Asia/Kolkata")
	custom := vtimezone(t, "testdata/caldav/outlook-custom-tz.ics")
	if loc, ok := MatchZone(custom, 2026, "Customized Time Zone Europe/Paris"); !ok || loc.String() != "Europe/Paris" {
		t.Errorf("Customized Time Zone, home Paris: %v %v", loc, ok)
	}
	if loc, ok := MatchZone(custom, 2026, "Customized Time Zone"); !ok || !sameClocks(loc, paris, 2026) {
		t.Errorf("Customized Time Zone: %v %v", loc, ok)
	}
	ny := vtimezone(t, "testdata/caldav/thunderbird-mozilla-tz.ics")
	if loc, ok := MatchZone(ny, 2026, "/mozilla.org/20050126_1/America/New_York"); !ok || loc.String() != "America/New_York" {
		t.Errorf("New York: %v %v", loc, ok)
	}
	if loc, ok := MatchZone(ny, 2010, ""); !ok || !sameClocks(loc, newYork, 2010) {
		t.Errorf("New York in 2010: %v %v", loc, ok)
	}
	// The VTIMEZONE says the rules since 2007: in 1990, New York changed
	// its clocks in April, so no zone keeps those clocks that year.
	if loc, ok := MatchZone(ny, 1990, "America/New_York"); ok {
		t.Errorf("New York's 2007 rules in 1990: %v", loc)
	}
	romance := vtimezone(t, "testdata/caldav/outlook-windows-tz.ics")
	if loc, ok := MatchZone(romance, 2027, "Romance Standard Time"); !ok || !sameClocks(loc, paris, 2027) {
		t.Errorf("Romance: %v %v", loc, ok)
	}
	parse := func(s string) *Component {
		cal, err := Parse(context.Background(), strings.NewReader("BEGIN:VCALENDAR\r\n"+s+"END:VCALENDAR\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		return cal.Children[0]
	}
	south := parse("BEGIN:VTIMEZONE\r\nTZID:AUS Eastern\r\nBEGIN:STANDARD\r\nDTSTART:20080406T030000\r\nRRULE:FREQ=YEARLY;BYDAY=1SU;BYMONTH=4\r\nTZOFFSETFROM:+1100\r\nTZOFFSETTO:+1000\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:20081005T020000\r\nRRULE:FREQ=YEARLY;BYDAY=1SU;BYMONTH=10\r\nTZOFFSETFROM:+1000\r\nTZOFFSETTO:+1100\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n")
	if loc, ok := MatchZone(south, 2026, "AUS Eastern Standard Time"); !ok || !sameClocks(loc, sydney, 2026) {
		t.Errorf("Sydney: %v %v", loc, ok)
	}
	fixed := parse("BEGIN:VTIMEZONE\r\nTZID:India\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:+0530\r\nTZOFFSETTO:+0530\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n")
	if loc, ok := MatchZone(fixed, 2026, "Kolkata"); !ok || loc.String() != "Asia/Kolkata" {
		t.Errorf("+05:30 near Kolkata: %v %v", loc, ok)
	}
	if loc, ok := MatchZone(fixed, 2026, ""); !ok || !sameClocks(loc, kolkata, 2026) {
		t.Errorf("+05:30: %v %v", loc, ok)
	}
	// Clocks no zone keeps, or a VTIMEZONE that does not read.
	for name, vtz := range map[string]*Component{
		"odd offset":   parse("BEGIN:VTIMEZONE\r\nTZID:X\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nTZOFFSETFROM:+0137\r\nTZOFFSETTO:+0137\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n"),
		"wrong change": parse("BEGIN:VTIMEZONE\r\nTZID:X\r\nBEGIN:STANDARD\r\nDTSTART:16010101T030000\r\nRRULE:FREQ=YEARLY;BYDAY=2SU;BYMONTH=10\r\nTZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\nDTSTART:16010101T020000\r\nRRULE:FREQ=YEARLY;BYDAY=-1SU;BYMONTH=3\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0200\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\n"),
		"no offset":    parse("BEGIN:VTIMEZONE\r\nTZID:X\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n"),
		"nothing":      parse("BEGIN:VTIMEZONE\r\nTZID:X\r\nEND:VTIMEZONE\r\n"),
		"weekly rule":  parse("BEGIN:VTIMEZONE\r\nTZID:X\r\nBEGIN:STANDARD\r\nDTSTART:16010101T000000\r\nRRULE:FREQ=WEEKLY\r\nTZOFFSETFROM:+0100\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n"),
	} {
		if loc, ok := MatchZone(vtz, 2026, ""); ok {
			t.Errorf("%s: matched %v", name, loc)
		}
	}
	if _, ok := MatchZone(custom, 1899, ""); ok {
		t.Error("a year before 1900")
	}
}

// TestZoneLists: every canonical zone and every zone of the Windows table
// loads from Go's own database, and the table is CLDR's whole.
func TestZoneLists(t *testing.T) {
	if n := len(canonicalZones); n < 400 || n > 500 {
		t.Errorf("%d canonical zones", n)
	}
	for _, z := range canonicalZones {
		if _, err := time.LoadLocation(z); err != nil {
			t.Errorf("%s: %v", z, err)
		}
	}
	if n := len(windowsZones); n < 140 {
		t.Errorf("%d Windows names", n)
	}
	for w, z := range windowsZones {
		if _, err := time.LoadLocation(z); err != nil {
			t.Errorf("%s -> %s: %v", w, z, err)
		}
	}
	z := &Zones{}
	for w, want := range map[string]string{
		"Romance Standard Time": "Europe/Paris", "Dateline Standard Time": "Etc/GMT+12",
		"Line Islands Standard Time": "Pacific/Kiritimati", "Yukon Standard Time": "America/Whitehorse",
		"India Standard Time": "Asia/Kolkata", "Customized Time Zone": "",
	} {
		loc, ok := z.Resolve(w)
		if want == "" && ok || want != "" && (!ok || loc.String() != want) {
			t.Errorf("%s: %v %v, want %q", w, loc, ok, want)
		}
	}
}
