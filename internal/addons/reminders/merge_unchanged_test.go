package reminders

import (
	"bytes"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// stored is a reminder as a device sees it: its revision (its ETag) and its
// text, kept or generated.
type stored struct {
	revision int64
	text     string
}

// snapshot reads every reminder of who by its UID.
func (e *env) snapshot(who addon.UserID) map[string]stored {
	e.t.Helper()
	list, err := ownedAll(e.t.Context(), e.db, who)
	if err != nil {
		e.t.Fatal(err)
	}
	out := map[string]stored{}
	for _, r := range list {
		text, err := textOf(e.t.Context(), e.db, r)
		if err != nil {
			e.t.Fatal(err)
		}
		out[r.uid] = stored{revision: r.revision, text: string(text)}
	}
	return out
}

// sameSnapshot fails the test on each reminder whose revision or text moved,
// but those of skip.
func sameSnapshot(t *testing.T, before, after map[string]stored, skip string) {
	t.Helper()
	if len(before) != len(after) {
		t.Errorf("%d reminders after, %d before", len(after), len(before))
	}
	for uid, b := range before {
		if uid == skip {
			continue
		}
		a, ok := after[uid]
		switch {
		case !ok:
			t.Errorf("%s: gone", uid)
		case a.revision != b.revision:
			t.Errorf("%s: revision %d -> %d (its ETag moved)", uid, b.revision, a.revision)
		case a.text != b.text:
			t.Errorf("%s: its text was written again:\n%s\n---\n%s", uid, b.text, a.text)
		}
	}
}

// TestMergeOfTheExportWritesNothing (#80): the export imported again with
// merge, as the archive "All my data" does, counts no reminder as updated
// and writes none: revisions (ETags) and texts stay, for the reminders made
// in the web and for those a device wrote. A reminder changed in the file is
// still updated, and counted.
func TestMergeOfTheExportWritesNothing(t *testing.T) {
	e := newImportEnv(t)
	e.seedICS()
	e.create(alex, `{"title":"Vider le grenier","due":{"date":"2026-12-05","time":null,"tz":"Europe/Paris"}}`)
	e.create(alex, `{"title":"Loyer","due":`+due("2026-11-30", "08:00")+`,"repeat":"monthly"}`)
	devices := 0
	for _, n := range todoCorpus(t) {
		if _, err := e.put(alex, n, readCorpus(t, n), nil, false); err == nil {
			devices++
		}
	}
	if devices < 5 {
		t.Fatalf("only %d texts of devices written", devices)
	}
	before := e.snapshot(alex)
	body := e.exportICS(alex)
	res := e.importICS(alex, "merge", body)
	if res.Updated != 0 || res.Added != 0 || res.Unchanged != len(before) {
		t.Errorf("merge of the export = added %d updated %d unchanged %d, want 0 0 %d",
			res.Added, res.Updated, res.Unchanged, len(before))
	}
	sameSnapshot(t, before, e.snapshot(alex), "")

	// A second export of the same reminders is the same file.
	if again := e.exportICS(alex); again != body {
		t.Errorf("the export moved after the merge")
	}

	// One reminder changed in the file: updated, and counted alone.
	changed := strings.Replace(body, "SUMMARY:Acheter du pain\r\n", "SUMMARY:Acheter du pain complet\r\n", 1)
	if changed == body {
		t.Fatal("the change is not in the file")
	}
	var uid string
	for u, s := range before {
		if strings.Contains(s.text, "SUMMARY:Acheter du pain\r\n") {
			uid = u
		}
	}
	res = e.importICS(alex, "merge", changed)
	if res.Updated != 1 || res.Added != 0 || res.Unchanged != len(before)-1 {
		t.Errorf("merge of one change = added %d updated %d unchanged %d", res.Added, res.Updated, res.Unchanged)
	}
	after := e.snapshot(alex)
	sameSnapshot(t, before, after, uid)
	if after[uid].revision == before[uid].revision || !strings.Contains(after[uid].text, "SUMMARY:Acheter du pain complet") {
		t.Errorf("the changed reminder: revision %d -> %d, text\n%s", before[uid].revision, after[uid].revision, after[uid].text)
	}

	// One text of a device changed in the file: updated too.
	dev := e.snapshot(alex)
	var devUID string
	for u, s := range dev {
		if strings.Contains(s.text, "PRODID:") && !strings.Contains(s.text, "Orrby") {
			devUID = u
			break
		}
	}
	if devUID == "" {
		t.Fatal("no text of a device")
	}
	body = e.exportICS(alex)
	i := strings.Index(body, "UID:"+devUID)
	if i < 0 {
		t.Fatalf("%s not in the export", devUID)
	}
	edited := body[:i] + "X-ALEX-NOTE:ajouté\r\n" + body[i:]
	res = e.importICS(alex, "merge", edited)
	if res.Updated != 1 || res.Unchanged != len(dev)-1 {
		t.Errorf("merge of a device's text changed = %+v", res)
	}
	got := e.snapshot(alex)
	sameSnapshot(t, dev, got, devUID)
	if got[devUID].revision == dev[devUID].revision || !strings.Contains(got[devUID].text, "X-ALEX-NOTE:ajouté") {
		t.Errorf("the device's reminder changed in the file was not written")
	}

	// A line changed in an occurrence changed on its own: updated too.
	dev = got
	body = e.exportICS(alex)
	i = strings.Index(body, "RECURRENCE-ID")
	if i < 0 {
		t.Fatal("no occurrence changed on its own in the export")
	}
	occUID := uidAround(t, body, i, "VTODO")
	res = e.importICS(alex, "merge", body[:i]+"X-ALEX-NOTE:occurrence\r\n"+body[i:])
	if res.Updated != 1 || res.Unchanged != len(dev)-1 {
		t.Errorf("merge of an occurrence changed = %+v", res)
	}
	got = e.snapshot(alex)
	sameSnapshot(t, dev, got, occUID)
	if got[occUID].revision == dev[occUID].revision {
		t.Errorf("the reminder whose occurrence changed in the file was not written")
	}
	assertConsistent(t, e.db, alex)
}

// uidAround is the UID of the component of type name around body[i].
func uidAround(t *testing.T, body string, i int, name string) string {
	t.Helper()
	from := strings.LastIndex(body[:i], "BEGIN:"+name+"\r\n")
	to := strings.Index(body[i:], "END:"+name+"\r\n")
	if from < 0 || to < 0 {
		t.Fatalf("no %s around %d", name, i)
	}
	for _, line := range strings.Split(body[from:i+to], "\r\n") {
		if uid, ok := strings.CutPrefix(line, "UID:"); ok {
			return uid
		}
	}
	t.Fatalf("no UID in the %s around %d", name, i)
	return ""
}

// TestMergeOfTheExportReadsTheSameAsAGet (#80): a reminder written by a
// device and imported again from the export reads back as the device
// wrote it, byte for byte.
func TestMergeOfTheExportReadsTheSameAsAGet(t *testing.T) {
	e := newImportEnv(t)
	body := readCorpus(t, "apple-reminder-advanced.ics")
	first := e.mustPut(alex, "plantes.ics", body)
	e.importICS(alex, "merge", e.exportICS(alex))
	it, ok := e.get(alex, "plantes.ics")
	if !ok || !bytes.Equal(it.Data, body) || it.ETag != first.ETag {
		t.Errorf("after the merge: found %v, ETag %q (was %q), same bytes %v", ok, it.ETag, first.ETag, bytes.Equal(it.Data, body))
	}
}

// TestMergeDateOnlyOfATimedReminder (#80): a due date at 00:00 that the
// file turns into a date without a time is a change, written and counted.
func TestMergeDateOnlyOfATimedReminder(t *testing.T) {
	e := newImportEnv(t)
	e.create(alex, `{"title":"Vider le grenier","due":`+due("2026-12-05", "00:00")+`}`)
	body := e.exportICS(alex)
	changed := strings.NewReplacer("DUE;TZID=Europe/Paris:20261205T000000", "DUE;VALUE=DATE:20261205",
		"DTSTART;TZID=Europe/Paris:20261205T000000", "DTSTART;VALUE=DATE:20261205").Replace(body)
	if changed == body {
		t.Fatalf("no due date to change in\n%s", body)
	}
	if res := e.importICS(alex, "merge", changed); res.Updated != 1 || res.Unchanged != 0 {
		t.Errorf("merge = %+v, want one updated", res)
	}
}

// TestMergeZoneRedefinedAloneKeepsTheText (#80): a file whose VTIMEZONE
// alone differs from the kept text's (the same TZID, other offsets) does
// not update the reminder: the export writes one VTIMEZONE per TZID, so the
// kept text keeps the definition its device sent (see sameText). A change
// here must be meant.
func TestMergeZoneRedefinedAloneKeepsTheText(t *testing.T) {
	const todo = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Example//Tasks//EN\r\n" +
		"BEGIN:VTIMEZONE\r\nTZID:Customized Time Zone\r\nBEGIN:STANDARD\r\nDTSTART:19700101T000000\r\n" +
		"TZOFFSETFROM:+0100\r\nTZOFFSETTO:+0100\r\nEND:STANDARD\r\nEND:VTIMEZONE\r\n" +
		"BEGIN:VTODO\r\nUID:zone-1@example.com\r\nDTSTAMP:20261201T000000Z\r\n" +
		"DUE;TZID=Customized Time Zone:20270104T090000\r\nSUMMARY:Arroser le jardin\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	e := newImportEnv(t)
	put := e.mustPut(alex, "zone.ics", []byte(todo))
	body := e.exportICS(alex)
	changed := strings.Replace(body, "TZOFFSETFROM:+0100\r\nTZOFFSETTO:+0100", "TZOFFSETFROM:+0500\r\nTZOFFSETTO:+0500", 1)
	if changed == body {
		t.Fatalf("the zone is not in the export:\n%s", body)
	}
	if res := e.importICS(alex, "merge", changed); res.Updated != 0 || res.Unchanged != 1 {
		t.Errorf("merge of a zone redefined alone = %+v, want unchanged", res)
	}
	if it, ok := e.get(alex, "zone.ics"); !ok || it.ETag != put.ETag || !bytes.Equal(it.Data, []byte(todo)) {
		t.Errorf("the kept text changed: ETag %q (was %q)\n%s", it.ETag, put.ETag, it.Data)
	}
}

// TestMergeWebReminderChanges (#80): a reminder of the web whose zone, time
// or alarm changes in the file is updated; a date without a time keeps its
// row.
func TestMergeWebReminderChanges(t *testing.T) {
	for _, c := range []struct {
		name, create, old, new string
		updated                int
	}{
		{"zone of a time", `{"title":"Loyer","due":` + due("2026-11-30", "08:00") + `}`,
			"TZID=Europe/Paris:20261130T080000", "TZID=America/New_York:20261130T080000", 1},
		{"time", `{"title":"Loyer","due":` + due("2026-11-30", "08:00") + `}`,
			"TZID=Europe/Paris:20261130T080000", "TZID=Europe/Paris:20261130T090000", 1},
		{"alarm added", `{"title":"Loyer","due":` + due("2026-11-30", "08:00") + `}`,
			"END:VTODO", "BEGIN:VALARM\r\nACTION:DISPLAY\r\nDESCRIPTION:x\r\nTRIGGER:-PT5M\r\nEND:VALARM\r\nEND:VTODO", 1},
		{"x- prop", `{"title":"Loyer","due":` + due("2026-11-30", "08:00") + `}`, "END:VTODO", "X-NOTE:oui\r\nEND:VTODO", 1},
		{"date only, nothing", `{"title":"Grenier","due":{"date":"2026-12-05","time":null,"tz":"America/New_York"}}`,
			"", "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newImportEnv(t)
			e.create(alex, c.create)
			before := e.snapshot(alex)
			body := e.exportICS(alex)
			changed := body
			if c.old != "" {
				if changed = strings.ReplaceAll(body, c.old, c.new); changed == body {
					t.Fatalf("%q not in\n%s", c.old, body)
				}
			}
			res := e.importICS(alex, "merge", changed)
			moved := 0
			for uid, b := range e.snapshot(alex) {
				if before[uid].revision != b.revision {
					moved++
				}
			}
			if res.Updated != c.updated || moved != c.updated {
				t.Errorf("updated %d, revisions moved %d, want %d\n%s", res.Updated, moved, c.updated, changed)
			}
		})
	}
}

// TestMergeChangeOfTheSameLength (#80): a device's to-do changed in the
// file by a line of the same length is updated: the texts are compared,
// not their lengths.
func TestMergeChangeOfTheSameLength(t *testing.T) {
	e := newImportEnv(t)
	put := e.mustPut(alex, "jardin.ics", seriesText("same-length@example.com", "DUE:20270104T090000\r\n", "X-NOTE:oui\r\n", ""))
	body := e.exportICS(alex)
	changed := strings.Replace(body, "X-NOTE:oui", "X-NOTE:non", 1)
	if changed == body {
		t.Fatalf("X-NOTE not in the export:\n%s", body)
	}
	if res := e.importICS(alex, "merge", changed); res.Updated != 1 {
		t.Errorf("merge = %+v, want updated 1", res)
	}
	if it, _ := e.get(alex, "jardin.ics"); it.ETag == put.ETag || !bytes.Contains(it.Data, []byte("X-NOTE:non")) {
		t.Errorf("not written: ETag %q (was %q)\n%s", it.ETag, put.ETag, it.Data)
	}
}
