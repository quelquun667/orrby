package api

import (
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverzone"
	"github.com/quelquun667/orrby/internal/storage"
)

// dayApartZone sets the server's time zone to one whose day at now is not
// UTC's: UTC+14 (Pacific/Kiritimati) from 10:00 UTC on, where it is past
// midnight already, and UTC-11 (Pacific/Pago_Pago) before, where it is
// still the day before. It gives the zone's day and UTC's. The test clock
// is the real time, kept so as not to age the sessions. serverzone.Set is
// global: the tests that call this are not t.Parallel.
func dayApartZone(t *testing.T, now time.Time) (zoneDay, utcDay string) {
	t.Helper()
	name := "Pacific/Pago_Pago"
	if now.UTC().Hour() >= 10 {
		name = "Pacific/Kiritimati"
	}
	loc := loadZone(t, name)
	serverzone.Set(loc)
	t.Cleanup(func() { serverzone.Set(nil) })
	zoneDay, utcDay = now.In(loc).Format(time.DateOnly), now.UTC().Format(time.DateOnly)
	if zoneDay == utcDay {
		t.Fatalf("%s and UTC give the same day at %s", name, now.UTC())
	}
	return zoneDay, utcDay
}

// TestZipNameServerZoneDay: the date in the name of a zip of several items
// is the server's day, not UTC's. Not parallel: serverzone.Set is global.
func TestZipNameServerZoneDay(t *testing.T) {
	f := newFilesTest(t)
	f.addFile("a", f.alexSpace, "", "a.txt", "alpha")
	f.addFile("b", f.alexSpace, "", "b.txt", "beta")
	zoneDay, utcDay := dayApartZone(t, f.srv.now())
	want := "Orrby-" + zoneDay + ".zip"

	if c := zipCheckOf(t, f.zipAsk(f.alexC, "a", "b")); c.Name != want {
		t.Errorf("plan name = %q, want %q (UTC's day: %s)", c.Name, want, utcDay)
	}
	rec := f.zipFetch(f.alexC, "a", "b")
	_ = readZip(t, rec)
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, `"`+want+`"`) {
		t.Errorf("Content-Disposition = %q, want %q (UTC's day: %s)", cd, want, utcDay)
	}
}

// TestRecoveryFileServerZoneDay: the files key's recovery file is dated
// with the server's day, by the Storage page's route and by `orrby
// files-key export`. Not parallel: serverzone.Set is global.
func TestRecoveryFileServerZoneDay(t *testing.T) {
	e, admin := newCryptEnv(t, storage.KindS3, nil)
	zoneDay, utcDay := dayApartZone(t, e.srv.now())

	f := e.cryptKey(admin)
	if want := "orrby-files-key-" + zoneDay + ".txt"; f.FileName != want {
		t.Errorf("file name = %q, want %q (UTC's day: %s)", f.FileName, want, utcDay)
	}
	if !strings.Contains(f.Text, "# Made: "+zoneDay+"\n") {
		t.Errorf("the route's file is not made on %s (UTC's day: %s)", zoneDay, utcDay)
	}
	_, body, err := e.srv.ExportFilesKey(t.Context(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "# Made: "+zoneDay+"\n") {
		t.Errorf("the command's file is not made on %s (UTC's day: %s)", zoneDay, utcDay)
	}
}
