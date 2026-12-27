package control

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// storageFake is the registry with the API server's StorageStatus and
// StorageCancel.
type storageFake struct {
	*fakeAdmin
	mu      sync.Mutex
	st      api.StorageMoveStatus
	cancels int
	err     error
}

func (f *storageFake) StorageStatus(context.Context) (api.StorageMoveStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st, nil
}

func (f *storageFake) StorageCancel(context.Context, string) (api.StorageMoveStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return api.StorageMoveStatus{}, f.err
	}
	f.cancels++
	f.st.State = "cancelling"
	return f.st, nil
}

func startStorage(t *testing.T, lang string) (string, *storageFake) {
	t.Helper()
	dir := shortDir(t)
	fake := &storageFake{fakeAdmin: newFake()}
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: lang,
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return dir, fake
}

var copyingStatus = api.StorageMoveStatus{State: "copying", From: "local", To: "s3", ToBucket: "orrby-files",
	DoneObjects: 12400, TotalObjects: 48213, DoneBytes: 31e9, TotalBytes: 112e9, SecondsLeft: 18 * 60}

func TestStorageCLI(t *testing.T) {
	for lang, want := range map[string]string{
		"fr": "Changement de stockage : copie en cours\nDe : disque local\nVers : S3 (orrby-files)\n" +
			"Fichiers : 12 400 / 48 213\nDonnées : 31 / 112 Go\nTemps restant : environ 18 min\n",
		"en": "Storage move: copying\nFrom: local disk\nTo: S3 (orrby-files)\n" +
			"Files: 12,400 / 48,213\nData: 31 / 112 GB\nTime left: about 18 min\n",
	} {
		dir, fake := startStorage(t, lang)
		fake.st = api.StorageMoveStatus{None: true, SecondsLeft: -1}
		code, out, errOut := run(dir, "", false, "storage", "status")
		if code != ExitOK || out != map[string]string{"fr": "Changement de stockage : aucun changement de stockage\n",
			"en": "Storage move: no storage move\n"}[lang] {
			t.Errorf("%s none = %d %q %q", lang, code, out, errOut)
		}
		// Without a move, a cancel is refused.
		fake.err = api.ErrStorageMoveNone
		if code, _, errOut := run(dir, "", false, "storage", "cancel", "--yes"); code != ExitFailed || errOut == "" {
			t.Errorf("%s cancel without a move = %d %q", lang, code, errOut)
		}
		fake.err = api.ErrMoveBadState
		if code, _, _ := run(dir, "", false, "storage", "cancel", "--yes"); code != ExitFailed {
			t.Errorf("%s cancel after the switch = %d", lang, code)
		}
		fake.err = nil
		fake.st = copyingStatus
		code, out, errOut = run(dir, "", false, "storage", "status")
		if code != ExitOK || out != want {
			t.Errorf("%s status = %d\n%q\nwant\n%q (%s)", lang, code, out, want, errOut)
		}
		// cancel: --yes, or the answer in a terminal.
		if code, _, errOut := run(dir, "", false, "storage", "cancel"); code != ExitUsage || !strings.Contains(errOut, "--yes") {
			t.Errorf("%s cancel without --yes = %d %q", lang, code, errOut)
		}
		if code, _, _ := run(dir, "n\n", true, "storage", "cancel"); code != ExitFailed {
			t.Errorf("%s cancel refused = %d", lang, code)
		}
		if fake.cancels != 0 {
			t.Fatalf("%s: cancelled without a yes", lang)
		}
		if code, out, _ := run(dir, "o\n", true, "storage", "cancel"); code != ExitOK || !strings.Contains(out, map[string]string{
			"fr": "annulation en cours", "en": "cancelling"}[lang]) {
			t.Errorf("%s cancel = %d %q", lang, code, out)
		}
		if code, _, _ := run(dir, "", false, "storage", "cancel", "--yes"); code != ExitOK || fake.cancels != 2 {
			t.Errorf("%s cancel --yes = %d, %d cancels", lang, code, fake.cancels)
		}
		for _, args := range [][]string{{"storage"}, {"storage", "stop"}, {"storage", "status", "--yes"}, {"storage", "cancel", "--force"}} {
			if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "orrby storage status") {
				t.Errorf("%v = %d %q", args, code, errOut)
			}
		}
	}
	// Orrby stopped: 3.
	if code, _, _ := run(shortDir(t), "", false, "storage", "status"); code != ExitNotRunning {
		t.Errorf("not running = %d", code)
	}
}

func TestStorageStateTexts(t *testing.T) {
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		st     api.StorageMoveStatus
		fr, en string
	}{
		{api.StorageMoveStatus{State: "paused", Reason: "outage"}, "en pause (le stockage ne répond plus)", "paused (the storage stopped answering)"},
		{api.StorageMoveStatus{State: "failed", Reason: "target_mismatch"}, "échec (le nouveau stockage garde un fichier incomplet)", "failed (the new storage keeps a file short)"},
		{api.StorageMoveStatus{State: "awaiting_approval", Problems: 1200}, "en attente de votre accord (1 200 fichiers illisibles)", "waiting for your approval (1,200 files could not be read)"},
		{api.StorageMoveStatus{State: "switched", SwitchedAt: at, OldBytes: 112e9}, "terminé le 13/12/2026 ; ancien stockage gardé (112 Go)", "done on 2026-12-13; old storage kept (112 GB)"},
		{api.StorageMoveStatus{State: "old_deleting"}, "ancien stockage en cours d’effacement", "erasing the old storage"},
		{api.StorageMoveStatus{State: "cancelling"}, "annulation en cours", "cancelling"},
	} {
		if got := storageStateText("fr", c.st, time.UTC); got != c.fr {
			t.Errorf("fr %s = %q", c.st.State, got)
		}
		if got := storageStateText("en", c.st, time.UTC); got != c.en {
			t.Errorf("en %s = %q", c.st.State, got)
		}
	}
	if got := duration("fr", 2*3600+30*60); got != "2 h 30" {
		t.Errorf("2 h 30 = %q", got)
	}
}

// TestStorageStatusServerZone: the command writes the day of the switch in
// the server's time zone, which the answer sends, not in the zone of its
// own process (`docker exec`); without it (an older server, or a zone the
// server does not know), in its own zone, as before. Not parallel:
// serverzone.Set is global.
func TestStorageStatusServerZone(t *testing.T) {
	at := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	// A zone whose day is not the process's: 02:00 on the 14th, else
	// 01:00 on the 13th.
	name := "Pacific/Kiritimati"
	if at.In(time.Local).Day() == 14 {
		name = "Pacific/Pago_Pago"
	}
	loc, err := serverzone.Resolve(name, serverzone.Machine{})
	if err != nil {
		t.Fatal(err)
	}
	serverzone.Set(loc)
	t.Cleanup(func() { serverzone.Set(nil) })
	day, own := at.In(loc).Format("2006-01-02"), at.In(time.Local).Format("2006-01-02")
	if day == own {
		t.Fatalf("%s and the process give the same day", name)
	}
	dir, fake := startStorage(t, "en")
	fake.st = api.StorageMoveStatus{State: "switched", SwitchedAt: at, OldBytes: 112e9}
	if code, out, errOut := run(dir, "", false, "storage", "status"); code != ExitOK || !strings.Contains(out, "done on "+day+";") {
		t.Errorf("status = %d %q %q, want the day %s (the process's: %s)", code, out, errOut, day, own)
	}
	if got := serverZoneName(at); got != name {
		t.Errorf("zone sent = %q, want %q", got, name)
	}
	if got := answerZone(name); got.String() != name {
		t.Errorf("answerZone(%q) = %s", name, got)
	}
	for _, sent := range []string{"", "Local", "Mars/Olympus", "../etc/localtime", "europe/paris"} {
		if got := answerZone(sent); got != time.Local {
			t.Errorf("answerZone(%q) = %s, want the process's zone", sent, got)
		}
	}
}
