package control

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

// Off a terminal, orrby backup check writes no progress line as it goes,
// and one line of the totals at the end, done = total (#142); at a
// terminal, the first line comes at once, as before. Both languages.
func TestBackupCheckProgressOffTerminal(t *testing.T) {
	steps := []serverbackup.Progress{
		{Step: serverbackup.StepObjects, ObjectsDone: 0, ObjectsTotal: 5, BytesDone: 268440576, BytesTotal: 403578547},
		{Step: serverbackup.StepObjects, ObjectsDone: 4, ObjectsTotal: 5, BytesDone: 400000000, BytesTotal: 403578547},
	}
	of := regexp.MustCompile(`(\d+) (?:of|sur) (\d+) \(`)
	for _, lang := range []string{"en", "fr"} {
		var buf bytes.Buffer
		progress, totals := checkProgress(&buf, lang, false)
		for _, p := range steps {
			progress(p)
		}
		totals()
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != 1 {
			t.Fatalf("%s: %d lines %q, want the totals alone", lang, len(lines), buf.String())
		}
		m := of.FindStringSubmatch(lines[0])
		if m == nil || m[1] != m[2] || m[2] != strconv.Itoa(5) || !strings.Contains(lines[0], "403578547 ") {
			t.Errorf("%s: totals line %q, want 5 of 5 and the bytes", lang, lines[0])
		}

		buf.Reset()
		progress, totals = checkProgress(&buf, lang, true)
		for _, p := range steps {
			progress(p)
		}
		totals()
		if got := strings.TrimSpace(buf.String()); got != progressLine(lang, steps[0]) {
			t.Errorf("%s: at a terminal %q, want the first line alone", lang, got)
		}
	}
	if writesToTerminal(&bytes.Buffer{}) {
		t.Error("a buffer taken for a terminal")
	}
}
