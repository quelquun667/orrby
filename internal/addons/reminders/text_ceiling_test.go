package reminders

import (
	"fmt"
	"strings"
	"testing"
)

// bigText is a to-do of about 50 KiB whose fields are a few bytes: the
// rest is an alarm and properties Orrby does not show.
func bigText(uid string) []byte {
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Test//EN\r\nBEGIN:VTODO\r\nUID:" + uid +
		"\r\nDTSTAMP:20261201T080000Z\r\nDUE:20261209T090000Z\r\nSUMMARY:x\r\n")
	for i := range 700 {
		fmt.Fprintf(&b, "X-ORRBY-TEST-%d:%s\r\n", i, strings.Repeat("y", 60))
	}
	b.WriteString("BEGIN:VALARM\r\nACTION:DISPLAY\r\nTRIGGER:-PT10M\r\nDESCRIPTION:" + strings.Repeat("z", 60) +
		"\r\nEND:VALARM\r\nEND:VTODO\r\nEND:VCALENDAR\r\n")
	return []byte(b.String())
}

// A text kept counts whole against the 32 MiB of an account, not only the
// fields Orrby shows: an account near the ceiling refuses it.
func TestKeptTextCountsWhole(t *testing.T) {
	e := newEnv(t)
	body := bigText("big")
	e.mustPut(alex, "big.ics", body)
	var size int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT text_bytes FROM a_reminders_reminders WHERE href = 'big.ics'`).
		Scan(&size); err != nil {
		t.Fatal(err)
	}
	if size != int64(len(body)) {
		t.Errorf("text_bytes = %d, want the %d bytes of the text", size, len(body))
	}
	if _, err := e.db.ExecContext(t.Context(), `UPDATE a_reminders_reminders SET text_bytes = ? WHERE href = 'big.ics'`,
		MaxBytesPerAccount-20<<10); err != nil {
		t.Fatal(err)
	}
	if _, err := e.put(alex, "big2.ics", bigText("big2"), nil, false); !strings.HasPrefix(syncCode(err), "507 reminders_too_much_text") {
		t.Errorf("a text over the ceiling = %q", syncCode(err))
	}
}
