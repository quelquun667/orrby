package calendar

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRealign (#135): the exceptions Orrby wrote on a series written in
// UTC while it read it on Paris' clock (1.13) are moved to the occurrence
// of the same rank on UTC's clock, and only those; everything else is left,
// with or without a word.
func TestRealign(t *testing.T) {
	const (
		summer = "DTSTART:20270705T233000Z\r\nDTEND:20270706T003000Z\r\nRRULE:FREQ=DAILY;COUNT=400\r\n"
		night  = "DTSTART:20270104T223000Z\r\nDTEND:20270104T233000Z\r\nRRULE:FREQ=DAILY;COUNT=400\r\n"
		moved  = "BEGIN:VEVENT\r\nUID:%s\r\nDTSTAMP:20261117T090002Z\r\nRECURRENCE-ID:20270709T223000Z\r\n" +
			"DTSTART:20270710T060000Z\r\nDTEND:20270710T070000Z\r\nSEQUENCE:2\r\nSUMMARY:Arrosage déplacé\r\nEND:VEVENT\r\n"
		stamp = "20270101T120000Z"
	)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name         string
		when, lines  string
		extra        string
		want, absent []string // lines the text has, and has no more
		moved        int
		left         []string
	}{
		{name: "summer: 3 July at 00:30 in Paris becomes 01:30", when: utcDaily,
			lines:  "SEQUENCE:3\r\nEXDATE:20270702T223000Z\r\n",
			want:   []string{"EXDATE:20270702T233000Z\r\n", "SEQUENCE:3\r\n", "LAST-MODIFIED:" + stamp, "DTSTAMP:" + stamp},
			absent: []string{"20270702T223000Z", "DTSTAMP:20261101T080000Z"}, moved: 1},
		{name: "winter: 10 January at 01:30 in Paris becomes 00:30", when: summer, lines: "EXDATE:20280110T003000Z\r\n",
			want: []string{"EXDATE:20280109T233000Z\r\n"}, moved: 1},
		{name: "the night of March and 30 October of a 22:30Z series, in one EXDATE", when: night,
			lines: "EXDATE:20270329T213000Z,20271030T213000Z,20271031T223000Z\r\n",
			want:  []string{"EXDATE:20270329T223000Z,20271030T223000Z,20271031T223000Z\r\n"}, moved: 2},
		{name: "31 October of a series started in summer", when: summer, lines: "EXDATE:20271101T003000Z\r\n",
			want: []string{"EXDATE:20271031T233000Z\r\n"}, moved: 1},
		{name: "an exception already on an occurrence", when: utcDaily, lines: "EXDATE:20270630T233000Z\r\n"},
		{name: "an exception that names nothing", when: utcDaily, lines: "EXDATE:20270702T120000Z\r\n",
			left: []string{"EXDATE:20270702T120000Z"}},
		{name: "a target an EXDATE names already", when: utcDaily,
			lines: "EXDATE:20270702T223000Z\r\nEXDATE:20270702T233000Z\r\n", left: []string{"EXDATE:20270702T223000Z"}},
		{name: "a target a RECURRENCE-ID names already", when: utcDaily, lines: "EXDATE:20270709T223000Z\r\n",
			extra: strings.Replace(moved, "20270709T223000Z", "20270709T233000Z", 1),
			left:  []string{"EXDATE:20270709T223000Z"}},
		{name: "a RECURRENCE-ID moved; its DTSTART stays", when: utcDaily, extra: moved,
			want: []string{"RECURRENCE-ID:20270709T233000Z\r\nDTSTART:20270710T060000Z\r\nDTEND:20270710T070000Z\r\n" +
				"SEQUENCE:2\r\nSUMMARY:Arrosage déplacé\r\nLAST-MODIFIED:" + stamp, "DTSTAMP:" + stamp},
			absent: []string{"DTSTAMP:20261117T090002Z", "20270709T223000Z"}, moved: 1},
		{name: "COUNT: the last occurrence moves, one past it is left", when: utcDaily,
			lines: "EXDATE:20270722T223000Z,20270723T223000Z\r\n",
			want:  []string{"EXDATE:20270722T233000Z,20270723T223000Z\r\n"}, moved: 1,
			left: []string{"EXDATE:20270723T223000Z"}},
		{name: "UNTIL that keeps the last occurrence",
			when:  "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;UNTIL=20270702T233000Z\r\n",
			lines: "EXDATE:20270702T223000Z\r\n", want: []string{"EXDATE:20270702T233000Z\r\n"}, moved: 1},
		{name: "UNTIL that cuts the last occurrence of the old reading",
			when:  "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=DAILY;UNTIL=20270702T230000Z\r\n",
			lines: "EXDATE:20270702T223000Z\r\n", left: []string{"EXDATE:20270702T223000Z"}},
		{name: "a weekly BYDAY whose UTC day is not Paris'",
			when:  "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=WEEKLY;BYDAY=MO\r\n",
			lines: "EXDATE:20270705T223000Z\r\n", left: []string{"EXDATE:20270705T223000Z"}},
		{name: "a TZID value", when: utcDaily, lines: "EXDATE;TZID=Europe/Paris:20270703T003000\r\n"},
		{name: "a VALUE=DATE value", when: utcDaily, lines: "EXDATE;VALUE=DATE:20270703\r\n"},
		{name: "a TZID series",
			when: "DTSTART;TZID=Europe/Paris:20270105T003000\r\nDTEND;TZID=Europe/Paris:20270105T013000\r\n" +
				"RRULE:FREQ=DAILY;COUNT=200\r\n", lines: "EXDATE:20270702T223000Z\r\n"},
		{name: "an RDATE", when: utcDaily, lines: "RDATE:20270801T100000Z\r\nEXDATE:20270702T223000Z\r\n"},
		{name: "an hourly rule", when: "DTSTART:20270104T233000Z\r\nDTEND:20270105T003000Z\r\nRRULE:FREQ=HOURLY\r\n",
			lines: "EXDATE:20270702T223000Z\r\n"},
		{name: "an event alone", when: "DTSTART:20270702T223000Z\r\nDTEND:20270702T233000Z\r\n", extra: moved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := eventText("realign@example.com", tc.when, tc.lines, tc.extra)
			res := parse(t, in)
			n, left := realign(res, paris, now)
			out := string(res.Encode())
			if n != tc.moved || !slices.Equal(left, tc.left) {
				t.Errorf("realign = %d %q, want %d %q", n, left, tc.moved, tc.left)
			}
			if tc.moved == 0 && out != string(in) {
				t.Errorf("text changed:\n%s", out)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("no %q in\n%s", w, out)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(out, a) {
					t.Errorf("%q still in\n%s", a, out)
				}
			}
			// Done twice, nothing moves: every exception is on an
			// occurrence of the series.
			if again, _ := realign(parse(t, []byte(out)), paris, now); again != 0 {
				t.Errorf("a second realign moved %d", again)
			}
		})
	}
	// A zero now leaves LAST-MODIFIED and DTSTAMP (an import).
	res := parse(t, eventText("realign@example.com", utcDaily, "EXDATE:20270702T223000Z\r\n", ""))
	if n, _ := realign(res, paris, time.Time{}); n != 1 || strings.Contains(string(res.Encode()), "LAST-MODIFIED") ||
		!strings.Contains(string(res.Encode()), "DTSTAMP:20261101T080000Z") {
		t.Errorf("realign without now = %d\n%s", n, res.Encode())
	}
}
