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

// resetFake is the registry with the API server's ResetTwoFactor: "alex"
// has two-step sign-in on until it is reset.
type resetFake struct {
	*fakeAdmin
	mu     sync.Mutex
	on     map[string]bool
	actors []string
}

func (f *resetFake) ResetTwoFactor(_ context.Context, actor, username string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	on, ok := f.on[username]
	switch {
	case !ok:
		return api.ErrUserNotFound
	case !on:
		return api.ErrTwoFactorOff
	}
	f.on[username] = false
	return nil
}

func TestTwoFactorReset(t *testing.T) {
	dir := shortDir(t)
	fake := &resetFake{fakeAdmin: newFake(), on: map[string]bool{"alex": true, "sam": false}}
	srv, err := Start(Options{Path: SocketPath(dir), Admin: fake, Lang: "en",
		Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)

	code, out, errOut := run(dir, "", false, "2fa", "reset", "alex")
	if code != ExitOK || !strings.HasPrefix(out, "Two-step sign-in is off for alex") {
		t.Fatalf("reset = %d %q %q", code, out, errOut)
	}
	if fake.on["alex"] || len(fake.actors) != 1 || !strings.HasPrefix(fake.actors[0], "local socket uid=") {
		t.Errorf("after reset: on=%v actors=%v", fake.on["alex"], fake.actors)
	}
	if code, _, errOut := run(dir, "", false, "2fa", "reset", "alex"); code != ExitFailed || !strings.Contains(errOut, "already off for alex") {
		t.Errorf("reset again = %d %q", code, errOut)
	}
	if code, _, errOut := run(dir, "", false, "2fa", "reset", "nobody"); code != ExitFailed || !strings.Contains(errOut, `No user "nobody"`) {
		t.Errorf("unknown user = %d %q", code, errOut)
	}
	// Wrong command lines send nothing.
	for _, args := range [][]string{{"2fa"}, {"2fa", "reset"}, {"2fa", "off", "alex"}, {"2fa", "reset", "--all"}, {"2fa", "reset", "a", "b"}} {
		if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "orrby 2fa reset <user>") {
			t.Errorf("%v = %d %q", args, code, errOut)
		}
	}
	if len(fake.actors) != 3 {
		t.Errorf("calls = %d, want 3", len(fake.actors))
	}
}

func TestTwoFactorResetNotRunning(t *testing.T) {
	dir := shortDir(t)
	code, _, errOut := run(dir, "", false, "2fa", "reset", "alex")
	if code != ExitNotRunning || !strings.Contains(errOut, "Orrby is not running") {
		t.Errorf("without Orrby = %d %q", code, errOut)
	}
}

// An Admin without ResetTwoFactor refuses the request.
func TestTwoFactorResetUnsupported(t *testing.T) {
	s := serve(t, "en", nil)
	if code, _, errOut := run(s.dir, "", false, "2fa", "reset", "alex"); code != ExitFailed || errOut == "" {
		t.Errorf("unsupported = %d %q", code, errOut)
	}
}
