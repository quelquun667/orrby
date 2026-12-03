package api

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/storage"
)

// TestSweepTrialDataDir runs one sweep tour on the data folder of a real
// Orrby with local storage, stopped first (ORRBY_SWEEP_TRIAL_DIR), as the
// binary would an hour after its start. A manual trial: it prints the tour.
func TestSweepTrialDataDir(t *testing.T) {
	dir := os.Getenv("ORRBY_SWEEP_TRIAL_DIR")
	if dir == "" {
		t.Skip("ORRBY_SWEEP_TRIAL_DIR is not set: no data folder to sweep")
	}
	conn, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // read by the test only
	blobs, err := storage.NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(Options{
		Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), DB: conn, MountsDir: t.TempDir(),
		PasswordParams: auth.Params{Memory: 64, Time: 1, Threads: 1},
		Storage:        blobs, DataDir: dir, UploadDir: filepath.Join(dir, "uploads"),
	})
	if err != nil {
		t.Fatal(err)
	}
	st := srv.sweepOrphans(t.Context())
	t.Logf("sweep: %+v", st)
	if st.Held != "" {
		t.Fatalf("sweep held: %s", st.Held)
	}
}
