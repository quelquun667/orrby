package control

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testBackupPass = "a long enough passphrase" //nolint:gosec // a test passphrase

func TestParseBackup(t *testing.T) {
	good := map[string]command{
		"backup --out /x/a.orrby":                           {op: OpBackup, out: "/x/a.orrby"},
		"backup --out=/x/a.orrby --passphrase-file /p":      {op: OpBackup, out: "/x/a.orrby", passFile: "/p"},
		"backup check --in /x/a.orrby":                      {op: opBackupCheck, in: "/x/a.orrby"},
		"backup check --passphrase-file=/p --in /x/a.orrby": {op: opBackupCheck, in: "/x/a.orrby", passFile: "/p"},
		"backup --help":                                     {op: OpBackup, help: true},
	}
	for line, want := range good {
		got, err := parse(strings.Fields(line))
		if err != nil || got != want {
			t.Errorf("%s: %+v, %v; want %+v", line, got, err, want)
		}
	}
	for _, line := range []string{
		"backup",
		"backup --in /x",
		"backup check --out /x",
		"backup --out /x --passphrase secret-on-the-command-line", // never an argument
		"backup --out /x --out /y",
		"backup --out",
		"backup check",
		"backup /x",
	} {
		if _, err := parse(strings.Fields(line)); err == nil {
			t.Errorf("%s: accepted", line)
		}
	}
}

func TestReadBackupPassphrase(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pass")
	if err := os.WriteFile(file, []byte("from the file passphrase\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := func(v string, terminal bool, answers ...string) Env {
		return Env{
			Getenv:   func(k string) string { return map[string]string{BackupPassphraseEnv: v}[k] },
			Terminal: terminal,
			ReadSecret: func(string) (string, error) {
				if len(answers) == 0 {
					return "", errors.New("no more answers")
				}
				a := answers[0]
				answers = answers[1:]
				return a, nil
			},
		}
	}
	cases := []struct {
		name  string
		c     command
		env   Env
		twice bool
		want  string
		err   error
	}{
		{"the file first", command{passFile: file}, env("from the variable", true, "typed"), true, "from the file passphrase", nil},
		{"then the variable", command{}, env("from the variable", true, "typed"), true, "from the variable", nil},
		{"then the terminal, twice", command{}, env("", true, "typed one", "typed one"), true, "typed one", nil},
		{"twice, not the same", command{}, env("", true, "typed one", "typed two"), true, "", errPassphraseMismatch},
		{"once for check", command{}, env("", true, "typed one"), false, "typed one", nil},
		{"no terminal", command{}, env("", false, "typed"), true, "", errNoPassphrase},
	}
	for _, c := range cases {
		got, err := readBackupPassphrase(c.c, c.env, c.twice)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %q, %v; want %q, %v", c.name, got, err, c.want, c.err)
		}
	}
	if _, err := readBackupPassphrase(command{passFile: filepath.Join(t.TempDir(), "none")}, env("x", true), true); err == nil {
		t.Error("a missing file was read")
	}
}

// Without a terminal and without a passphrase, the command stops with a
// code that is not 0, before asking Orrby anything.
func TestBackupCommandWithoutPassphrase(t *testing.T) {
	dir := t.TempDir()
	var out, errOut bytes.Buffer
	code := Main([]string{"backup", "--out", filepath.Join(dir, "a.orrby")}, Env{
		DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en",
		Getenv: func(string) string { return "" },
	})
	if code != ExitFailed || !strings.Contains(errOut.String(), "No passphrase") {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
	// A passphrase, but no Orrby running: 1, and it says so.
	errOut.Reset()
	code = Main([]string{"backup", "--out", filepath.Join(dir, "a.orrby")}, Env{
		DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en",
		Getenv: func(k string) string { return map[string]string{BackupPassphraseEnv: testBackupPass}[k] },
	})
	if code != ExitFailed || !strings.Contains(errOut.String(), "Orrby is not running") ||
		strings.Contains(errOut.String()+out.String(), testBackupPass) {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
	// Too short.
	errOut.Reset()
	code = Main([]string{"backup", "check", "--in", filepath.Join(dir, "a.orrby")}, Env{
		DataDir: dir, Stdout: &out, Stderr: &errOut, Lang: "en",
		Getenv: func(k string) string { return map[string]string{BackupPassphraseEnv: "short"}[k] },
	})
	if code != ExitFailed || !strings.Contains(errOut.String(), "at least 12") {
		t.Errorf("code %d, stderr %q", code, errOut.String())
	}
}

func TestBackupMessagesInBothLanguages(t *testing.T) {
	for key := range backupMessages["en"] {
		if backupMessages["fr"][key] == "" {
			t.Errorf("%s has no French text", key)
		}
	}
	if len(backupMessages["fr"]) != len(backupMessages["en"]) {
		t.Error("the languages differ")
	}
}
