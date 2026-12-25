package control

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// goneAtCopy is a storage whose object lost is still measured (Stat) but
// gone when the backup comes to copy it (Open): an object missing while
// the backup was written.
type goneAtCopy struct {
	storage.Storage
	lost string
}

func (g goneAtCopy) Open(ctx context.Context, key string) (storage.Object, error) {
	if key == g.lost {
		return nil, storage.ErrNotFound
	}
	return g.Storage.Open(ctx, key)
}

// Off a terminal, orrby backup check of a backup one of whose objects went
// missing while it was written: the line of the totals says what was read
// (1 of 2), and the line of the missing objects above it says the same
// thing (1 missing), never "2 of 2" then (#142). Both languages.
//
//nolint:misspell // French messages
func TestBackupCheckTotalsAgreeWithTheMissing(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(t.Context(), conn, filepath.Join(dir, "backups"), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	st, err := storage.NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	kept, lost := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	q := []string{
		`INSERT INTO users (id, username, password_hash, is_admin) VALUES (1, 'alex', 'x', 1)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1)`,
	}
	for i, key := range []string{kept, lost} {
		content := strings.Repeat("x", 100*(i+1))
		if _, err := st.Put(t.Context(), key, strings.NewReader(content)); err != nil {
			t.Fatal(err)
		}
		q = append(q, `INSERT INTO nodes (id, space_id, name, is_dir, size, object_key) VALUES ('n`+strconv.Itoa(i)+
			`', 1, 'f`+strconv.Itoa(i)+`.txt', 0, `+strconv.Itoa(len(content))+`, '`+key+`')`)
	}
	for _, s := range q {
		if _, err := conn.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	snap, err := serverbackup.Snapshot(t.Context(), conn, filepath.Join(dir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	m, end, err := serverbackup.WriteOpen(t.Context(), &buf, serverbackup.Source{
		DatabaseCopy: snap, SecretKey: []byte("c2VjcmV0IGtleQ==\n"), Storage: goneAtCopy{st, lost}, OrrbyVersion: "1.12.0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.Objects != 2 || end.Objects != 1 || end.MissingCount != 1 {
		t.Fatalf("manifest %d objects, end %d with %d missing, want 2, 1 and 1", m.Objects, end.Objects, end.MissingCount)
	}
	path := filepath.Join(dir, "missing.orrby")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	of := regexp.MustCompile(`(?m)^(?:Files: |Fichiers : )(\d+) (?:of|sur) (\d+) \(`)
	for _, lang := range []string{"en", "fr"} {
		var out, errOut bytes.Buffer
		code := Main([]string{"backup", "check", "--in", path}, Env{
			DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: lang, Terminal: true,
			Getenv: func(string) string { return "" },
			ReadSecret: func(string) (string, error) {
				t.Error("a passphrase was asked for a backup without one")
				return "", errors.New("no")
			},
		})
		if code != ExitOK {
			t.Fatalf("%s: code %d, stderr %q", lang, code, errOut.String())
		}
		got := out.String()
		if !strings.Contains(got, bmsg(lang, "summary_missing", 1)+"\n") {
			t.Fatalf("%s: stdout %q lacks the line of 1 missing object", lang, got)
		}
		lines := of.FindAllStringSubmatch(got, -1)
		if len(lines) != 1 {
			t.Fatalf("%s: %d lines of totals in %q, want 1", lang, len(lines), got)
		}
		done, _ := strconv.Atoi(lines[0][1])
		total, _ := strconv.Atoi(lines[0][2])
		if done != 1 || total != 2 || done+int(end.MissingCount) != total {
			t.Errorf("%s: totals %d of %d next to %d missing, want 1 of 2", lang, done, total, end.MissingCount)
		}
	}
}
