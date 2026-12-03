package control

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// accessFake is the registry with the API server's ResetPassword and
// ResetSecrets (#303): "alex" is local, "lou" a directory account, "sam"
// local and disabled by an administrator.
type accessFake struct {
	*fakeAdmin
	mu      sync.Mutex
	resets  []string
	secrets int
}

func (f *accessFake) ResetPassword(_ context.Context, _, username string, enable bool) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch username {
	case "alex":
		f.resets = append(f.resets, username)
		return "Temp-Pass-123", false, nil
	case "sam":
		if !enable {
			return "", false, api.ErrUserDisabled
		}
		f.resets = append(f.resets, username)
		return "Temp-Pass-456", true, nil
	case "lou":
		return "", false, api.ErrNotLocal
	}
	return "", false, api.ErrUserNotFound
}

func (f *accessFake) ResetSecrets(context.Context, string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets++
	return "/data/backups/orrby-before-vault-reset.db", nil
}

func startAccess(t *testing.T) (string, *accessFake) {
	t.Helper()
	dir := shortDir(t)
	fake := &accessFake{fakeAdmin: newFake()}
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: "en",
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	return dir, fake
}

func TestAdminResetPassword(t *testing.T) {
	dir, fake := startAccess(t)
	code, out, errOut := run(dir, "", false, "admin", "reset-password", "alex")
	if code != ExitOK || !strings.Contains(out, "Temporary password of alex") || !strings.Contains(out, "Temp-Pass-123") {
		t.Fatalf("reset = %d %q %q", code, out, errOut)
	}
	if code, _, errOut := run(dir, "", false, "admin", "reset-password", "lou"); code != ExitFailed || !strings.Contains(errOut, "directory") {
		t.Errorf("a directory account = %d %q", code, errOut)
	}
	if code, _, errOut := run(dir, "", false, "admin", "reset-password", "nobody"); code != ExitFailed || !strings.Contains(errOut, `No user "nobody"`) {
		t.Errorf("unknown user = %d %q", code, errOut)
	}
	for _, args := range [][]string{{"admin"}, {"admin", "reset-password"}, {"admin", "reset", "alex"}, {"admin", "reset-password", "--all"}} {
		if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "orrby admin reset-password <user>") {
			t.Errorf("%v = %d %q", args, code, errOut)
		}
	}
	if len(fake.resets) != 1 {
		t.Errorf("resets = %v", fake.resets)
	}
}

func TestSecretsReset(t *testing.T) {
	dir, fake := startAccess(t)
	// Not a terminal: --yes is needed.
	if code, _, errOut := run(dir, "", false, "secrets", "reset"); code != ExitUsage || !strings.Contains(errOut, "--yes") {
		t.Errorf("without --yes = %d %q", code, errOut)
	}
	// A terminal: the word must be typed.
	if code, _, _ := run(dir, "no\n", true, "secrets", "reset"); code != ExitFailed {
		t.Errorf("a wrong word = %d", code)
	}
	if fake.secrets != 0 {
		t.Fatal("secrets erased without a confirmation")
	}
	if code, out, errOut := run(dir, "reset\n", true, "secrets", "reset"); code != ExitOK || !strings.Contains(out, "orrby-before-vault-reset.db") {
		t.Errorf("typed = %d %q %q", code, out, errOut)
	}
	if code, _, errOut := run(dir, "", false, "secrets", "reset", "--yes"); code != ExitOK {
		t.Errorf("--yes = %d %q", code, errOut)
	}
	if code, _, _ := run(dir, "", false, "secrets", "wipe"); code != ExitUsage {
		t.Errorf("a wrong line = %d", code)
	}
	if fake.secrets != 2 {
		t.Errorf("secrets resets = %d, want 2", fake.secrets)
	}
}

// F6: an account an administrator disabled is refused without --enable,
// and the refusal says how; with --enable (before or after the name), the
// command says it enabled it.
func TestAdminResetPasswordOfADisabledAccount(t *testing.T) {
	dir, fake := startAccess(t)
	code, out, errOut := run(dir, "", false, "admin", "reset-password", "sam")
	if code != ExitFailed || !strings.Contains(errOut, "disabled by an administrator") ||
		!strings.Contains(errOut, "orrby admin reset-password --enable sam") || strings.Contains(out, "Temp-Pass") {
		t.Errorf("without --enable = %d %q %q", code, out, errOut)
	}
	for _, args := range [][]string{
		{"admin", "reset-password", "--enable", "sam"},
		{"admin", "reset-password", "sam", "--enable"},
	} {
		code, out, errOut := run(dir, "", false, args...)
		if code != ExitOK || !strings.Contains(out, "it is enabled again") || !strings.Contains(out, "Temp-Pass-456") {
			t.Errorf("%v = %d %q %q", args, code, out, errOut)
		}
	}
	// An enabled account: --enable says nothing about enabling.
	if code, out, _ := run(dir, "", false, "admin", "reset-password", "--enable", "alex"); code != ExitOK || strings.Contains(out, "enabled again") {
		t.Errorf("--enable on an enabled account = %d %q", code, out)
	}
	for _, args := range [][]string{
		{"admin", "reset-password", "--enable"},
		{"admin", "reset-password", "--enable", "--enable", "sam"},
		{"admin", "reset-password", "sam", "alex"},
		{"admin", "reset-password", "--force", "sam"},
	} {
		if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "--enable") {
			t.Errorf("%v = %d %q", args, code, errOut)
		}
	}
	if len(fake.resets) != 3 {
		t.Errorf("resets = %v", fake.resets)
	}
}
