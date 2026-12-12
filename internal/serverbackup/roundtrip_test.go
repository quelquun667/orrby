package serverbackup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/storage"
)

// A backup of a real migrated database with files, an old version, an
// addon's object and a thumbnail comes back whole: written, checked,
// restored to a new local storage, put in place.
func TestRoundTrip(t *testing.T) {
	s := newServer(t)
	copyPath := s.snapshot()
	var archive bytes.Buffer
	var steps []string
	m, e, err := Write(t.Context(), &archive, testPassphrase, Source{
		DatabaseCopy: copyPath, SecretKey: s.key, Storage: s.st, OrrbyVersion: "1.4.0",
	}, func(p Progress) {
		if len(steps) == 0 || steps[len(steps)-1] != p.Step {
			steps = append(steps, p.Step)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(steps, []string{StepDatabase, StepObjects}) {
		t.Errorf("steps: %v", steps)
	}
	var objectBytes int64
	for k := range s.objects {
		info, err := s.st.Stat(t.Context(), k)
		if err != nil {
			t.Fatal(err)
		}
		objectBytes += info.Size
	}
	info, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	want := Manifest{Format: FormatVersion, OrrbyVersion: "1.4.0", Schema: s.schema, CreatedAt: m.CreatedAt,
		Storage: StorageInfo{Kind: "local"}, Accounts: 1, Spaces: 2,
		Objects: int64(len(s.objects)), ObjectBytes: objectBytes, DatabaseBytes: info.Size(),
		Mounts: []Mount{{Name: "Photos", Path: "/mnt/photos"}}, Components: []string{"notes"}, Protection: ProtectionPassphrase}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("manifest:\n got %+v\nwant %+v", m, want)
	}
	if e.Objects != int64(len(s.objects)) || e.ObjectBytes != objectBytes || e.MissingCount != 0 || len(e.Missing) != 0 {
		t.Errorf("closing record: %+v", e)
	}

	got, err := ReadManifest(t.Context(), bytes.NewReader(archive.Bytes()), testPassphrase)
	if err != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("ReadManifest: %+v, %v", got, err)
	}
	cm, ce, err := Check(t.Context(), bytes.NewReader(archive.Bytes()), testPassphrase, nil)
	if err != nil || !reflect.DeepEqual(cm, m) || !reflect.DeepEqual(ce, e) {
		t.Fatalf("Check: %+v %+v, %v", cm, ce, err)
	}

	target, dir := localTarget(t, s.schema)
	// The new server's own database and key, which a restore puts aside.
	for name, content := range map[string]string{"orrby.db": "new install", "orrby.db-wal": "wal", "secret.key": "new key"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rm, re, err := Restore(t.Context(), bytes.NewReader(archive.Bytes()), testPassphrase, target, nil)
	if err != nil || !reflect.DeepEqual(rm, m) || !reflect.DeepEqual(re, e) {
		t.Fatalf("Restore: %+v %+v, %v", rm, re, err)
	}
	if read(dir, "secret.key") != "new key" {
		t.Fatal("Restore changed the running server's key")
	}
	restored, err := Recover(dir, nil)
	if err != nil || !restored {
		t.Fatalf("Recover: %v, %v", restored, err)
	}
	if got, want := fileSum(t, filepath.Join(dir, "orrby.db")), fileSum(t, copyPath); got != want {
		t.Error("the restored database differs from the copy")
	}
	if got := fileSum(t, filepath.Join(dir, "secret.key")); got != sum(s.key) {
		t.Error("the restored key differs")
	}
	for _, gone := range []string{"orrby.db-wal", "orrby.db-shm", StagingDir} {
		if _, err := os.Lstat(filepath.Join(dir, gone)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left in the data folder: %v", gone, err)
		}
	}
	restoredStore, err := storage.NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range s.objects {
		obj, err := restoredStore.Open(t.Context(), key)
		if err != nil {
			t.Fatalf("object %s: %v", key, err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(obj)
		_ = obj.Close()
		if sum(b.Bytes()) != want {
			t.Errorf("object %s differs", key)
		}
	}
	var count int
	_ = restoredStore.List(t.Context(), func(storage.Listed) error { count++; return nil })
	if count != len(s.objects) {
		t.Errorf("the restored storage holds %d objects, want %d (no orphan)", count, len(s.objects))
	}
	asides, _ := filepath.Glob(filepath.Join(dir, "backups", "before-restore-*", "*"))
	var names []string
	for _, a := range asides {
		names = append(names, filepath.Base(a))
	}
	slices.Sort(names)
	if !reflect.DeepEqual(names, []string{"orrby.db", "orrby.db-wal", "secret.key"}) {
		t.Errorf("put aside: %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(asides[0]), "secret.key")); string(b) != "new key" {
		t.Error("the old key is not the one put aside")
	}
	if again, err := Recover(dir, nil); err != nil || again {
		t.Errorf("a second Recover: %v, %v", again, err)
	}
}

// RemoveSnapshots removes the copies Snapshot wrote, half-written ones too,
// and nothing else.
func TestRemoveSnapshots(t *testing.T) {
	s := newServer(t)
	dir := filepath.Join(s.dir, "tmp")
	done := s.snapshot()
	others := []string{"orrby-1-to-2-20261205T030000Z.db", "notes.txt", "orrby-server-backup-x.db"}
	half := filepath.Base(done) + ".tmp"
	for _, n := range append([]string{half}, others...) {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := RemoveSnapshots(dir); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	slices.Sort(others)
	if !reflect.DeepEqual(left, others) {
		t.Errorf("left %v, want %v", left, others)
	}
	if err := RemoveSnapshots(filepath.Join(dir, "none")); err != nil {
		t.Errorf("a missing folder: %v", err)
	}
}

// EstimateOf counts the objects the live database names, once each.
func TestEstimateOf(t *testing.T) {
	s := newServer(t)
	e, err := EstimateOf(t.Context(), s.conn)
	if err != nil {
		t.Fatal(err)
	}
	if e.Objects != int64(len(s.objects)) || e.DatabaseBytes <= 0 || e.ObjectBytes <= 0 {
		t.Errorf("estimate %+v, %d objects", e, len(s.objects))
	}
}

// An object the copy names that the storage lacks is listed, not fatal.
func TestMissingObjectIsListed(t *testing.T) {
	s := newServer(t)
	mem := newMem()
	var lost string
	for key := range s.objects {
		obj, err := s.st.Open(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mem.Put(t.Context(), key, obj); err != nil {
			t.Fatal(err)
		}
		_ = obj.Close()
		if lost == "" || key < lost {
			lost = key
		}
	}
	_ = mem.Delete(t.Context(), lost)
	var out bytes.Buffer
	m, e, err := Write(t.Context(), &out, testPassphrase, Source{DatabaseCopy: s.snapshot(), SecretKey: s.key, Storage: mem}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.MissingCount != 1 || !reflect.DeepEqual(e.Missing, []string{lost}) || m.Objects != int64(len(s.objects)-1) {
		t.Fatalf("missing %v (%d), manifest objects %d", e.Missing, e.MissingCount, m.Objects)
	}
	if _, ce, err := Check(t.Context(), bytes.NewReader(out.Bytes()), testPassphrase, nil); err != nil || ce.MissingCount != 1 {
		t.Fatalf("Check: %+v, %v", ce, err)
	}
}

// A restore resumed after a stop keeps the objects already written with
// the right size and writes the others again.
func TestRestoreKeepsObjectsAlreadyThere(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	keys := make([]string, 0, len(s.objects))
	for k := range s.objects {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	mem := newMem()
	src, _ := s.st.Open(t.Context(), keys[0])
	_, _ = mem.Put(t.Context(), keys[0], src)
	_ = src.Close()
	_, _ = mem.Put(t.Context(), keys[1], bytes.NewReader([]byte("half")))
	mem.puts = nil
	dir := t.TempDir()
	_, _, err := Restore(t.Context(), bytes.NewReader(archive), testPassphrase, Target{DataDir: dir, KnownSchema: s.schema,
		Storage: func(context.Context, string, []byte) (storage.Storage, error) { return mem, nil }}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(mem.puts, keys[0]) || !slices.Contains(mem.puts, keys[1]) || len(mem.puts) != len(keys)-1 {
		t.Errorf("written again: %v", mem.puts)
	}
	for _, k := range keys {
		obj, err := mem.Open(t.Context(), k)
		if err != nil {
			t.Fatal(err)
		}
		var b bytes.Buffer
		_, _ = b.ReadFrom(obj)
		if sum(b.Bytes()) != s.objects[k] {
			t.Errorf("object %s differs", k)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, StagingDir, readyFile)); err != nil {
		t.Errorf("the staging folder is not ready: %v", err)
	}
}

func TestWrongPassphrase(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	if _, err := ReadManifest(t.Context(), bytes.NewReader(archive), "another long passphrase"); !errors.Is(err, ErrPassphrase) {
		t.Errorf("ReadManifest: %v", err)
	}
	if _, _, err := Check(t.Context(), bytes.NewReader(archive), "another long passphrase", nil); !errors.Is(err, ErrPassphrase) {
		t.Errorf("Check: %v", err)
	}
	target, dir := localTarget(t, s.schema)
	if _, _, err := Restore(t.Context(), bytes.NewReader(archive), "another long passphrase", target, nil); !errors.Is(err, ErrPassphrase) {
		t.Errorf("Restore: %v", err)
	}
	noStaging(t, dir)
	if _, _, err := Write(t.Context(), &bytes.Buffer{}, "short", Source{}, nil); !errors.Is(err, ErrPassphraseTooShort) {
		t.Errorf("Write with a short passphrase: %v", err)
	}
}

// A cut archive never leaves a ready restore, wherever it is cut.
func TestTruncatedArchive(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	for _, n := range []int{0, 20, 200, len(archive) / 4, len(archive) / 2, len(archive) - 600, len(archive) - 100, len(archive) - 1} {
		cut := archive[:n]
		_, _, err := Check(t.Context(), bytes.NewReader(cut), testPassphrase, nil)
		if !errors.Is(err, ErrIncomplete) && !errors.Is(err, ErrNotBackup) {
			t.Errorf("Check cut at %d/%d: %v", n, len(archive), err)
		}
		target, dir := localTarget(t, s.schema)
		_, _, err = Restore(t.Context(), bytes.NewReader(cut), testPassphrase, target, nil)
		if !errors.Is(err, ErrIncomplete) && !errors.Is(err, ErrNotBackup) {
			t.Errorf("Restore cut at %d/%d: %v", n, len(archive), err)
		}
		noStaging(t, dir)
	}
}

// A backup of a newer schema is refused before anything is written.
func TestTooNew(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	called := false
	dir := t.TempDir()
	_, _, err := Restore(t.Context(), bytes.NewReader(archive), testPassphrase, Target{DataDir: dir, KnownSchema: s.schema - 1,
		Storage: func(context.Context, string, []byte) (storage.Storage, error) { called = true; return newMem(), nil }}, nil)
	if !errors.Is(err, ErrTooNew) {
		t.Fatalf("Restore: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 || called {
		t.Errorf("written: %v, storage opened: %v", entries, called)
	}
}

// Every failure of a restore removes the staging folder.
func TestRestoreFailuresLeaveNothingReady(t *testing.T) {
	s := newServer(t)
	archive, _, _ := s.backup()
	restore := func(t *testing.T, ctx context.Context, st func(context.Context, string, []byte) (storage.Storage, error)) (string, error) {
		dir := t.TempDir()
		_, _, err := Restore(ctx, bytes.NewReader(archive), testPassphrase, Target{DataDir: dir, KnownSchema: s.schema, Storage: st}, nil)
		return dir, err
	}
	t.Run("storage unreachable", func(t *testing.T) {
		dir, err := restore(t, t.Context(), func(context.Context, string, []byte) (storage.Storage, error) {
			return nil, errors.New("no route to the bucket")
		})
		if !errors.Is(err, ErrStorage) {
			t.Errorf("err %v", err)
		}
		noStaging(t, dir)
	})
	t.Run("storage refuses writes", func(t *testing.T) {
		mem := newMem()
		mem.putErr = errors.New("access denied")
		dir, err := restore(t, t.Context(), func(context.Context, string, []byte) (storage.Storage, error) { return mem, nil })
		if !errors.Is(err, ErrStorage) {
			t.Errorf("err %v", err)
		}
		noStaging(t, dir)
	})
	for _, full := range []syscall.Errno{syscall.ENOSPC, syscall.EDQUOT} {
		t.Run("storage full: "+full.Error(), func(t *testing.T) {
			mem := newMem()
			mem.putErr = &os.PathError{Op: "write", Path: "objects/x", Err: full}
			dir, err := restore(t, t.Context(), func(context.Context, string, []byte) (storage.Storage, error) { return mem, nil })
			if !errors.Is(err, ErrNoSpace) {
				t.Errorf("err %v, want ErrNoSpace", err)
			}
			noStaging(t, dir)
		})
		t.Run("disk full: "+full.Error(), func(t *testing.T) {
			if err := diskError(&os.PathError{Op: "write", Path: "orrby.db", Err: full}); !errors.Is(err, ErrNoSpace) {
				t.Errorf("diskError = %v, want ErrNoSpace", err)
			}
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		mem := newMem()
		dir, err := restore(t, ctx, func(context.Context, string, []byte) (storage.Storage, error) {
			cancel()
			return mem, nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err %v", err)
		}
		noStaging(t, dir)
	})
	t.Run("no room for the database", func(t *testing.T) {
		old := freeSpace
		freeSpace = func(string) (int64, error) { return restoreMargin, nil }
		defer func() { freeSpace = old }()
		dir, err := restore(t, t.Context(), func(context.Context, string, []byte) (storage.Storage, error) { return newMem(), nil })
		if !errors.Is(err, ErrNoSpace) {
			t.Errorf("err %v", err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("written: %v", entries)
		}
	})
	t.Run("a ready restore is replaced, not kept, when the next one fails", func(t *testing.T) {
		dir := t.TempDir()
		target := Target{DataDir: dir, KnownSchema: s.schema,
			Storage: func(context.Context, string, []byte) (storage.Storage, error) { return newMem(), nil }}
		if _, _, err := Restore(t.Context(), bytes.NewReader(archive), testPassphrase, target, nil); err != nil {
			t.Fatal(err)
		}
		_, _, err := Restore(t.Context(), bytes.NewReader(archive[:len(archive)/2]), testPassphrase, target, nil)
		if err == nil {
			t.Fatal("a cut archive restored")
		}
		noStaging(t, dir)
	})
}

// A backup whose database carries the tables of the components, filled or
// emptied again, is a valid backup: Check and Restore give the migrations of
// the components of this build to the database check, so their tables and
// version tables are not taken for a foreign database.
func TestRoundTripWithComponentTables(t *testing.T) {
	var withMigrations []addon.Addon
	for _, a := range all.Addons() {
		if a.Migrations() != nil {
			withMigrations = append(withMigrations, a)
		}
	}
	if len(withMigrations) < 2 {
		t.Fatalf("the build has %d components with migrations, the cases need at least 2", len(withMigrations))
	}
	provider := func(t *testing.T, conn *sql.DB, a addon.Addon) *goose.Provider {
		t.Helper()
		p, err := goose.NewProvider(goose.DialectSQLite3, conn, a.Migrations(),
			goose.WithTableName(addon.VersionTable(a.Manifest().ID)), goose.WithDisableGlobalRegistry(true))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, conn *sql.DB)
	}{
		{"no component", func(*testing.T, *sql.DB) {}},
		{"all components", func(t *testing.T, conn *sql.DB) {
			for _, a := range withMigrations {
				if _, err := provider(t, conn, a).Up(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"all components migrated, then down to 0", func(t *testing.T, conn *sql.DB) {
			for _, a := range withMigrations {
				p := provider(t, conn, a)
				if _, err := p.Up(t.Context()); err != nil {
					t.Fatal(err)
				}
				if _, err := p.DownTo(t.Context(), 0); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"one component", func(t *testing.T, conn *sql.DB) {
			if _, err := provider(t, conn, withMigrations[0]).Up(t.Context()); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			tc.setup(t, s.conn)
			archive, m, _ := s.backup()
			if _, _, err := Check(t.Context(), bytes.NewReader(archive), testPassphrase, nil); err != nil {
				t.Fatalf("Check: %v", err)
			}
			target, _ := localTarget(t, m.Schema)
			if _, _, err := Restore(t.Context(), bytes.NewReader(archive), testPassphrase, target, nil); err != nil {
				t.Fatalf("Restore: %v", err)
			}
		})
	}
}
