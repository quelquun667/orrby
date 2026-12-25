package control

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/serverbackup"
)

// Off a terminal, orrby backup check writes no progress line as it goes,
// and one line of the totals at the end (#142): what was read, of what the
// manifest counts, so 5 of 5 when every object was read, and 4 of 5 when
// one went missing while the backup was written, never 5 of 5 then. At a
// terminal, the first line comes at once, as before. Both languages.
func TestBackupCheckProgressOffTerminal(t *testing.T) {
	first := serverbackup.Progress{Step: serverbackup.StepObjects, ObjectsDone: 0, ObjectsTotal: 5, BytesDone: 268440576, BytesTotal: 403578547}
	steps := []serverbackup.Progress{
		first,
		{Step: serverbackup.StepObjects, ObjectsDone: 4, ObjectsTotal: 5, BytesDone: 400000000, BytesTotal: 403578547},
		{Step: serverbackup.StepObjects, ObjectsDone: 5, ObjectsTotal: 5, BytesDone: 403578547, BytesTotal: 403578547},
	}
	missing := steps[:2] // the last object went missing: the check ends at 4 of 5
	of := regexp.MustCompile(`(\d+) (?:of|sur) (\d+) \((\d+) `)
	for _, lang := range []string{"en", "fr"} {
		for _, c := range []struct {
			steps            []serverbackup.Progress
			done, total, rdb string
		}{
			{steps, "5", "5", "403578547"},
			{missing, "4", "5", "400000000"},
		} {
			var buf bytes.Buffer
			progress, totals := checkProgress(&buf, lang, false)
			for _, p := range c.steps {
				progress(p)
			}
			totals()
			lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("%s: %d lines %q, want the totals alone", lang, len(lines), buf.String())
			}
			m := of.FindStringSubmatch(lines[0])
			if m == nil || m[1] != c.done || m[2] != c.total || m[3] != c.rdb || !strings.Contains(lines[0], "403578547 ") {
				t.Errorf("%s: totals line %q, want %s of %s and %s of the bytes read", lang, lines[0], c.done, c.total, c.rdb)
			}
		}

		var buf bytes.Buffer
		progress, totals := checkProgress(&buf, lang, true)
		for _, p := range steps {
			progress(p)
		}
		totals()
		if got := strings.TrimSpace(buf.String()); got != progressLine(lang, first) {
			t.Errorf("%s: at a terminal %q, want the first line alone", lang, got)
		}
	}
	if writesToTerminal(&bytes.Buffer{}) {
		t.Error("a buffer taken for a terminal")
	}
}
