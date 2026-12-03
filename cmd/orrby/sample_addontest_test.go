//go:build addontest

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const sampleBuilt = true

// sampleCommands adds the sample addon, removes it keeping its data, then
// erases it, against the running binary.
func sampleCommands(t *testing.T, env []string, dir string, log *syncBuffer) {
	t.Helper()
	if code, out, errOut := runOrrby(t, env, "install", "sample"); code != 0 || out != "sample added.\n" {
		t.Fatalf("install sample = %d %q %q", code, out, errOut)
	}
	if code, out, _ := runOrrby(t, env, "list"); code != 0 || !listedAs(out, "sample", "added") {
		t.Errorf("list after install = %d %q", code, out)
	}
	if code, out, _ := runOrrby(t, env, "uninstall", "sample"); code != 0 || !strings.Contains(out, "its data is kept") {
		t.Errorf("uninstall sample = %d %q", code, out)
	}
	if code, _, errOut := runOrrby(t, env, "uninstall", "sample", "--erase"); code != 2 || !strings.Contains(errOut, "--confirm sample") {
		t.Errorf("erase without a terminal = %d %q", code, errOut)
	}
	if code, out, errOut := runOrrby(t, env, "uninstall", "sample", "--erase", "--confirm", "sample"); code != 0 || !strings.Contains(out, "data erased") {
		t.Errorf("erase sample = %d %q %q", code, out, errOut)
	}
	copies, _ := filepath.Glob(filepath.Join(dir, "data", "backups", "orrby-before-addons-*.db"))
	if len(copies) == 0 {
		t.Error("no copy of the database before the erase")
	}
	if want := fmt.Sprintf(`"by":"local socket uid=%d"`, os.Geteuid()); !strings.Contains(log.String(), want) {
		t.Errorf("the server log does not name %s:\n%s", want, log.String())
	}
}

// listedAs reports whether the table of `orrby list` shows the component
// name at version 0.1.0 in state. The columns are as wide as their longest
// cell, which the other components of the build decide.
func listedAs(out, name, state string) bool {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `\s+0\.1\.0\s+` + regexp.QuoteMeta(state) + `$`).MatchString(out)
}
