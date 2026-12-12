package control

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/agecrypt"
)

// orrby backup --no-passphrase and orrby backup check of a backup without
// a passphrase (1.8.0).

func TestParseBackupNoPassphrase(t *testing.T) {
	c, err := parse(strings.Fields("backup --out /x/a.orrby --no-passphrase"))
	if err != nil || !c.noPass || c.out != "/x/a.orrby" {
		t.Errorf("parse = %+v, %v", c, err)
	}
	for _, args := range []string{
		"backup check --in /x/a.orrby --no-passphrase",
		"backup --out /x/a.orrby --no-passphrase --no-passphrase",
		"backup --out /x/a.orrby --no-passphrase=1",
	} {
		var ue usageError
		if _, err := parse(strings.Fields(args)); !errors.As(err, &ue) {
			t.Errorf("%s: err = %v, want a usage error", args, err)
		}
	}
}

// --no-passphrase with a passphrase from a file or the variable: 2, and
// nothing is asked of Orrby.
func TestBackupNoPassphraseConflict(t *testing.T) {
	dir := t.TempDir()
	passFile := filepath.Join(dir, "pass")
	if err := os.WriteFile(passFile, []byte(testBackupPass), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		args []string
		env  map[string]string
	}{
		"variable": {args: []string{"backup", "--out", filepath.Join(dir, "a.orrby"), "--no-passphrase"},
			env: map[string]string{BackupPassphraseEnv: testBackupPass}},
		"file": {args: []string{"backup", "--out", filepath.Join(dir, "a.orrby"), "--no-passphrase", "--passphrase-file", passFile}},
	} {
		var out, errOut bytes.Buffer
		code := Main(tc.args, Env{DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en",
			Getenv: func(k string) string { return tc.env[k] }})
		if code != ExitUsage || !strings.Contains(errOut.String(), "--no-passphrase cannot go with") {
			t.Errorf("%s: code %d, stderr %q", name, code, errOut.String())
		}
		if strings.Contains(errOut.String(), "not running") {
			t.Errorf("%s: the command dialed Orrby: %q", name, errOut.String())
		}
	}
}

// Outside a terminal, --no-passphrase asks nothing: it warns on stderr and
// goes on (here, to an Orrby that is not running).
func TestBackupNoPassphraseWarns(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	code := Main([]string{"backup", "--out", filepath.Join(dir, "a.orrby"), "--no-passphrase"}, Env{
		DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en",
		Getenv: func(string) string { return "" },
		ReadSecret: func(string) (string, error) {
			t.Error("a passphrase was asked")
			return "", errors.New("no")
		},
	})
	got := errOut.String()
	if code != ExitFailed || !strings.Contains(got, "this backup has no passphrase") ||
		!strings.Contains(got, "Orrby is not running") || strings.Contains(got, "No passphrase") {
		t.Errorf("code %d, stderr %q", code, got)
	}
}

// check reads the header first: a file without a passphrase is read without
// asking one (here it is not a whole backup, which check then says).
func TestBackupCheckOpenAsksNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "open.orrby")
	f, err := os.Create(path) //nolint:gosec // G304: the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	w, err := agecrypt.EncryptOpen(f)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("not a tar")); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(w.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	code := Main([]string{"backup", "check", "--in", path}, Env{
		DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en", Terminal: true,
		Getenv: func(string) string { return "" },
		ReadSecret: func(string) (string, error) {
			t.Error("a passphrase was asked for a backup without one")
			return "", errors.New("no")
		},
	})
	// Not a tar inside: "incomplete"; never a question about a passphrase.
	if code != ExitFailed || !strings.Contains(errOut.String(), "The backup is incomplete") || strings.Contains(errOut.String(), "passphrase") {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
	// A recipient of a newer Orrby: "newer version", without a question.
	newer := filepath.Join(dir, "newer.orrby")
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the test's own folder
	if err != nil {
		t.Fatal(err)
	}
	//nolint:gosec // G703: the test's own folder
	if err := os.WriteFile(newer, bytes.Replace(raw, []byte("-> orrby-open "), []byte("-> orrby-zzzz "), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	code = Main([]string{"backup", "check", "--in", newer}, Env{
		DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en", Terminal: true,
		Getenv: func(string) string { return "" },
		ReadSecret: func(string) (string, error) {
			t.Error("a passphrase was asked for a backup of a newer Orrby")
			return "", errors.New("no")
		},
	})
	if code != ExitFailed || !strings.Contains(errOut.String(), "newer version of Orrby") {
		t.Errorf("newer: code %d, stderr %q", code, errOut.String())
	}
}
