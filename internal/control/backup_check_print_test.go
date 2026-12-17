package control

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// writeS3Backup writes, without a passphrase, a backup of a server whose
// files are encrypted in an S3 bucket.
func writeS3Backup(t *testing.T, dir string) string {
	t.Helper()
	conn, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(t.Context(), conn, filepath.Join(dir, "backups"), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`UPDATE files_crypt SET state = 'encrypting', key_id = '0123456789abcdef'`,
		`UPDATE files_crypt SET state = 'on'`,
		`INSERT INTO settings (key, value) VALUES ('` + storage.SettingKind + `', '` + storage.KindS3 + `')`,
		`INSERT INTO settings (key, value) VALUES ('` + storage.SettingS3Endpoint + `', 'https://s3.example.test')`,
		`INSERT INTO settings (key, value) VALUES ('` + storage.SettingS3Bucket + `', 'orrby-test')`,
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	st, err := storage.NewLocal(filepath.Join(dir, "files"))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := serverbackup.Snapshot(t.Context(), conn, filepath.Join(dir, "tmp"))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	m, _, err := serverbackup.WriteOpen(t.Context(), &buf, serverbackup.Source{
		DatabaseCopy: snap, SecretKey: []byte("c2VjcmV0IGtleQ==\n"), Storage: st, OrrbyVersion: "1.12.0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if m.FilesCrypt != "on" || m.Storage.Kind != storage.KindS3 {
		t.Fatalf("manifest %q on %q, want the files encrypted on S3", m.FilesCrypt, m.Storage.Kind)
	}
	path := filepath.Join(dir, "s3.orrby")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// orrby backup check of a backup of encrypted files on S3 prints the line
// about the encryption on its output, in both languages (V5): the line is
// not only worded, it is shown.
//
//nolint:misspell // French messages
func TestBackupCheckPrintsTheFilesLine(t *testing.T) {
	dir := t.TempDir()
	path := writeS3Backup(t, dir)
	for _, c := range []struct{ lang, line string }{
		{"en", "Files will be encrypted in the bucket after the restore."},
		{"fr", "Les fichiers seront chiffrés dans le compartiment après la restauration."},
	} {
		var out, errOut bytes.Buffer
		code := Main([]string{"backup", "check", "--in", path}, Env{
			DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: c.lang, Terminal: true,
			Getenv: func(string) string { return "" },
			ReadSecret: func(string) (string, error) {
				t.Error("a passphrase was asked for a backup without one")
				return "", errors.New("no")
			},
		})
		if code != ExitOK {
			t.Fatalf("%s: code %d, stderr %q", c.lang, code, errOut.String())
		}
		if !strings.Contains(out.String(), c.line+"\n") {
			t.Errorf("%s: stdout %q lacks the line %q", c.lang, out.String(), c.line)
		}
	}
}
