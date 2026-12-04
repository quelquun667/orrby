package calendar

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon/dataport"
	"github.com/quelquun667/orrby/internal/addon/ical"
)

func calendarOf(events ...string) string {
	return "BEGIN:VCALENDAR\r\n" + strings.Join(events, "") + "END:VCALENDAR\r\n"
}

func vevent(lines ...string) string {
	return "BEGIN:VEVENT\r\n" + strings.Join(lines, "\r\n") + "\r\nEND:VEVENT\r\n"
}

func reasonsOf(file *icsFile) []string {
	var out []string
	for _, s := range file.skipped {
		out = append(out, s.Reason)
	}
	return out
}

// TestReadTooLargeAndDuplicate: an event over the reader's limits is
// skipped too_large; a second event of an identifier is skipped
// duplicate and the first one kept.
func TestReadTooLargeAndDuplicate(t *testing.T) {
	data := calendarOf(
		vevent("UID:a", "SUMMARY:First", "DTSTART:20261204T090000Z"),
		vevent("UID:a", "SUMMARY:Second", "DTSTART:20261205T090000Z"),
		vevent("UID:b", "SUMMARY:Big", "DTSTART:20261204T090000Z",
			"X-A;P="+strings.Repeat("v,", ical.MaxParamValues)+"v:x"))
	file, err := readICS(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := reasonsOf(file); !slices.Equal(got, []string{dataport.Duplicate, dataport.TooLarge}) ||
		file.skipped[0].Name != "Second" || file.skipped[1].Name != "Big" {
		t.Errorf("skipped %+v", file.skipped)
	}
	if len(file.items) != 1 || file.items[0].f.title != "First" || file.total != 1 {
		t.Errorf("items %d, total %d", len(file.items), file.total)
	}
}

// TestReadSkippedBounded: past dataport.MaxListed, the skipped events are
// counted, not kept.
func TestReadSkippedBounded(t *testing.T) {
	var b []string
	for i := range dataport.MaxListed + 50 {
		b = append(b, vevent("UID:u"+strconv.Itoa(i), "SUMMARY:no start"))
	}
	file, err := readICS(strings.NewReader(calendarOf(b...)), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.skipped) != dataport.MaxListed || file.more != 50 {
		t.Errorf("skipped %d, more %d", len(file.skipped), file.more)
	}
}

// TestReadExdatesStopAtCeiling: the EXDATEs of an event stop being kept
// one past MaxExceptionsPerEvent, which skips the event at the import.
func TestReadExdatesStopAtCeiling(t *testing.T) {
	var dates []string
	day := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range MaxExceptionsPerEvent + 500 {
		dates = append(dates, day.AddDate(0, 0, i).Format("20060102"))
	}
	data := calendarOf(vevent("UID:a", "SUMMARY:Daily", "DTSTART;VALUE=DATE:20270101", "RRULE:FREQ=DAILY",
		"EXDATE;VALUE=DATE:"+strings.Join(dates, ",")))
	file, err := readICS(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.items) != 1 || len(file.items[0].xs) != MaxExceptionsPerEvent+1 {
		t.Fatalf("items %d, exceptions %d", len(file.items), len(file.items[0].xs))
	}
}

// movedAt is a changed occurrence of the daily series "a" on day of
// January 2027.
func movedAt(day int, extra ...string) string {
	d := strconv.Itoa(20270100 + day)
	return vevent(append([]string{"UID:a", "RECURRENCE-ID;TZID=Europe/Paris:" + d + "T090000",
		"SUMMARY:Moved " + strconv.Itoa(day), "DTSTART;TZID=Europe/Paris:" + d + "T110000",
		"DTEND;TZID=Europe/Paris:" + d + "T120000"}, extra...)...)
}

var dailyA = vevent("UID:a", "SUMMARY:Daily", "DTSTART;TZID=Europe/Paris:20270101T090000",
	"DTEND;TZID=Europe/Paris:20270101T100000", "RRULE:FREQ=DAILY")

// TestReadMovedBeforeOrAfter: a changed occurrence reads the same before
// its series (kept slim until it comes) as after it.
func TestReadMovedBeforeOrAfter(t *testing.T) {
	x := movedAt(3, "DESCRIPTION:Room 2", "LOCATION:Lyon", "COLOR:red", "ATTENDEE:mailto:alex@example.com",
		"X-BIG:"+strings.Repeat("z", 1000), "BEGIN:VALARM", "ACTION:DISPLAY", "END:VALARM")
	after, err := readICS(strings.NewReader(calendarOf(dailyA, x)), 100)
	if err != nil {
		t.Fatal(err)
	}
	before, err := readICS(strings.NewReader(calendarOf(x, dailyA)), 100)
	if err != nil {
		t.Fatal(err)
	}
	a, b := after.items[0], before.items[0]
	if len(a.xs) != 1 || len(b.xs) != 1 {
		t.Fatalf("exceptions %d and %d", len(a.xs), len(b.xs))
	}
	for k, xa := range a.xs {
		if xb := b.xs[k]; xb != xa || xa.fields.place != "Lyon" || xa.fields.description != "Room 2" {
			t.Errorf("after %+v\nbefore %+v", xa, xb)
		}
	}
	if !slices.Equal(a.lost, b.lost) || len(a.lost) == 0 {
		t.Errorf("lost after %v, before %v", a.lost, b.lost)
	}
}

// TestReadMovedBounded: changed occurrences waiting for their series stop
// being kept one past MaxExceptionsPerEvent (the rest is skipped invalid);
// those of an identifier never met are skipped invalid at the end.
func TestReadMovedBounded(t *testing.T) {
	var parts []string
	for day := 1; day <= MaxExceptionsPerEvent+3; day++ {
		start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, day)
		d := start.Format("20060102")
		parts = append(parts, vevent("UID:a", "RECURRENCE-ID;TZID=Europe/Paris:"+d+"T090000", "SUMMARY:m",
			"DTSTART;TZID=Europe/Paris:"+d+"T110000"))
	}
	parts = append(parts, strings.Replace(movedAt(2), "UID:a", "UID:nobody", 1), dailyA)
	file, err := readICS(strings.NewReader(calendarOf(parts...)), 100)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(file.items[0].xs); n != MaxExceptionsPerEvent+1 {
		t.Errorf("%d exceptions kept", n)
	}
	if got := len(file.skipped) + file.more; got != 3 {
		t.Errorf("%d skipped: %v", got, reasonsOf(file))
	}
}

// TestReadStopsWithContext: a client gone stops the reading.
func TestReadStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := readICSIn(ctx, strings.NewReader(calendarOf(dailyA)), 100, time.UTC)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

// TestReadPendingBounded: past maxPending changed occurrences waiting for
// their series, the next one is skipped too_large.
func TestReadPendingBounded(t *testing.T) {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\n")
	for i := range maxPending {
		b.WriteString("BEGIN:VEVENT\r\nUID:o" + strconv.Itoa(i) + "\r\nRECURRENCE-ID:20270102T090000Z\r\nEND:VEVENT\r\n")
	}
	b.WriteString(movedAt(3) + dailyA + "END:VCALENDAR\r\n")
	file, err := readICS(strings.NewReader(b.String()), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(file.items) != 1 || len(file.items[0].xs) != 0 || file.skipped[0].Reason != dataport.TooLarge {
		t.Errorf("exceptions %d, first skipped %+v", len(file.items[0].xs), file.skipped[0])
	}
	if got := len(file.skipped) + file.more; got != maxPending+1 {
		t.Errorf("%d skipped", got)
	}
}

// TestReadUntilPastMaxYear: an UNTIL past the years Orrby takes ends the
// series at the last of them, and the event is listed simplified.
func TestReadUntilPastMaxYear(t *testing.T) {
	data := calendarOf(vevent("UID:a", "SUMMARY:Daily", "DTSTART:20270101T090000Z",
		"RRULE:FREQ=DAILY;UNTIL=99991231T235959Z"))
	file, err := readICS(strings.NewReader(data), 100)
	if err != nil {
		t.Fatal(err)
	}
	in := file.items[0]
	if in.until.Year != 2999 || in.until.Month != time.December || in.until.Day != 31 ||
		!slices.Contains(in.lost, dataport.LostRepeat) {
		t.Errorf("until %v, lost %v", in.until, in.lost)
	}
}

// TestReadMovedAfterSeriesBounded: changed occurrences after their series
// stop being kept one past MaxExceptionsPerEvent too.
func TestReadMovedAfterSeriesBounded(t *testing.T) {
	parts := []string{dailyA}
	for day := 1; day <= MaxExceptionsPerEvent+3; day++ {
		d := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, day).Format("20060102")
		parts = append(parts, vevent("UID:a", "RECURRENCE-ID;TZID=Europe/Paris:"+d+"T090000", "SUMMARY:m",
			"DTSTART;TZID=Europe/Paris:"+d+"T110000"))
	}
	file, err := readICS(strings.NewReader(calendarOf(parts...)), 100)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(file.items[0].xs); n != MaxExceptionsPerEvent+1 {
		t.Errorf("%d exceptions kept", n)
	}
}
