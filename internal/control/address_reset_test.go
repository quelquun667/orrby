package control

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

// addressFake is the registry with the API server's ResetBaseURL (#95): the
// saved address is cleared once, then there is none; env is ORRBY_BASE_URL.
type addressFake struct {
	*fakeAdmin
	mu     sync.Mutex
	saved  string
	env    string
	fail   bool
	resets int
}

func (f *addressFake) ResetAddress(context.Context) (old, env string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return "", "", errors.New("database is locked")
	}
	f.resets++
	old, f.saved = f.saved, ""
	return old, f.env, nil
}

func startAddress(t *testing.T, saved, env string) (string, *addressFake) {
	t.Helper()
	dir := shortDir(t)
	fake := &addressFake{fakeAdmin: newFake(), saved: saved, env: env}
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: "en",
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return dir, fake
}

func TestParseAddressReset(t *testing.T) {
	c, err := parse([]string{"admin", "reset-address"})
	if err != nil || c.op != OpAddressReset || c.user != "" {
		t.Fatalf("parse = %+v, %v", c, err)
	}
	for _, args := range [][]string{
		{"admin", "reset-address", "https://files.example.com"},
		{"admin", "reset-address", "--yes"},
		{"admin", "reset-address", "alex", "--enable"},
	} {
		_, err := parse(args)
		var ue usageError
		if !errors.As(err, &ue) || ue.key != "address_reset_usage" {
			t.Errorf("parse(%v) = %v, want address_reset_usage", args, err)
		}
	}
}

func TestAdminResetAddress(t *testing.T) {
	dir, fake := startAddress(t, "https://typo.example", "")
	code, out, errOut := run(dir, "", false, "admin", "reset-address")
	if code != ExitOK || !strings.Contains(out, "Orrby's saved address (https://typo.example) is cleared") ||
		strings.Contains(out, "ORRBY_BASE_URL") {
		t.Fatalf("reset = %d %q %q", code, out, errOut)
	}
	// Nothing saved any more: said, still 0.
	code, out, errOut = run(dir, "", false, "admin", "reset-address")
	if code != ExitOK || strings.TrimSpace(out) != "No address was saved." {
		t.Errorf("second reset = %d %q %q", code, out, errOut)
	}
	// An argument: refused before the socket, with the right line.
	for _, args := range [][]string{{"admin", "reset-address", "x"}, {"admin", "reset-address", "--yes"}} {
		if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "orrby admin reset-address") {
			t.Errorf("%v = %d %q", args, code, errOut)
		}
	}
	if fake.resets != 2 {
		t.Errorf("resets = %d, want 2", fake.resets)
	}
	// The help names the command.
	if _, out, _ := run(dir, "", false, "--help"); !strings.Contains(out, "orrby admin reset-address") {
		t.Errorf("the help does not name reset-address: %q", out)
	}
}

// ORRBY_BASE_URL set: the saved address is cleared all the same, and the
// command says the variable still wins.
func TestAdminResetAddressWithEnv(t *testing.T) {
	dir, _ := startAddress(t, "https://saved.example", "https://env.example")
	code, out, errOut := run(dir, "", false, "admin", "reset-address")
	if code != ExitOK || !strings.Contains(out, "(https://saved.example) is cleared") ||
		!strings.Contains(out, "ORRBY_BASE_URL (https://env.example) is still set and wins") {
		t.Fatalf("reset = %d %q %q", code, out, errOut)
	}
	code, out, _ = run(dir, "", false, "admin", "reset-address")
	if code != ExitOK || !strings.Contains(out, "No address was saved.") || !strings.Contains(out, "is still set and wins") {
		t.Errorf("second reset = %d %q", code, out)
	}
}

func TestAdminResetAddressFailsOrNotRunning(t *testing.T) {
	dir, fake := startAddress(t, "https://typo.example", "")
	fake.fail = true
	if code, out, errOut := run(dir, "", false, "admin", "reset-address"); code != ExitFailed || out != "" ||
		!strings.Contains(errOut, "nothing was changed") {
		t.Errorf("a failed reset = %d %q %q", code, out, errOut)
	}
	// No Orrby on this data directory.
	none := shortDir(t)
	if code, _, errOut := run(none, "", false, "admin", "reset-address"); code != ExitNotRunning ||
		!strings.Contains(errOut, SocketPath(none)) {
		t.Errorf("not running = %d %q", code, errOut)
	}
}

// The French texts of the command, as the contract writes them.
func TestAddressResetMessagesFrench(t *testing.T) {
	if got := msg("fr", "address_reset", "https://typo.example"); got !=
		"L'adresse enregistrée d'Orrby (https://typo.example) est effacée : Orrby accepte de nouveau toute adresse." {
		t.Errorf("fr address_reset = %q", got)
	}
	if got := msg("fr", "address_reset_none"); got != "Aucune adresse n'était enregistrée." {
		t.Errorf("fr address_reset_none = %q", got)
	}
	if got := msg("fr", "address_reset_env", "https://env.example"); !strings.Contains(got, "l'emporte : retirez-la du fichier Compose") {
		t.Errorf("fr address_reset_env = %q", got)
	}
}
