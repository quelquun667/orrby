//go:build linux

package control

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// atAdmin counts as the registry does, with the state and added_at read.
type atAdmin struct {
	*fakeAdmin
	from, addedAt string
}

func (a atAdmin) Impact(_ context.Context, id string) (api.AddonImpact, error) {
	return api.AddonImpact{ID: id, Counts: []api.AddonImpactCount{}, Warnings: []string{}, From: a.from, AddedAt: a.addedAt}, nil
}

// The erase sends the added_at read with the counts (#173), none when the
// component had no row: the registry refuses it if the component was added
// again since, even in the same state again.
func TestEraseSendsTheAddedAtCounted(t *testing.T) {
	for _, at := range []string{"2026-11-15T10:00:00Z", ""} {
		dir := shortDir(t)
		fake := newFake()
		srv, err := Start(Options{Path: SocketPath(dir), Admin: atAdmin{fake, api.AddonFromRemoved, at}, Lang: "en", Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := run(dir, "", false, "uninstall", "sample", "--erase", "--confirm", "sample"); code != ExitOK {
			t.Fatalf("erase = %d %q %q", code, out, errOut)
		}
		srv.Close()
		if len(fake.changes) != 1 {
			t.Fatalf("changes %+v", fake.changes)
		}
		got := fake.changes[0][0].AddedAt
		if (at == "") != (got == nil) || (got != nil && *got != at) {
			t.Fatalf("added at %q: sent %v", at, got)
		}
	}
	// addedAt goes with an erase only.
	s := serve(t, "en", nil)
	resp := s.srv.do("test", Request{V: Version, Op: OpUninstall, ID: "sample", AddedAt: "2026-11-15T10:00:00Z"})
	if resp.Error == nil || resp.Error.Code != CodeBadRequest {
		t.Fatalf("addedAt without an erase: %+v", resp.Error)
	}
}

// stoppedAtFake is a stopped database where sample was added at a date.
type stoppedAtFake struct{ stoppedFake }

func (stoppedAtFake) List(context.Context) ([]api.AddonRow, error) {
	return []api.AddonRow{{ID: "sample", Version: "0.1.0", State: "removed", AddedAt: "2026-11-15T10:00:00Z"},
		{ID: "tasks", Version: "0.2.0"}}, nil
}

// Stopped, the erase is saved with the added_at the database holds, and
// the start sends it; after an erase saved before, none.
func TestEraseSavedWithTheAddedAtStored(t *testing.T) {
	dir := shortDir(t)
	for _, want := range []string{"2026-11-15T10:00:00Z", ""} {
		var out, errOut bytes.Buffer
		if code := Main([]string{"uninstall", "sample", "--erase", "--confirm", "sample"},
			Env{DataDir: dir, Lang: "en", Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut, Stopped: stoppedAtFake{}}); code != ExitOK {
			t.Fatalf("erase = %d %q %q", code, out.String(), errOut.String())
		}
		saved := pendingOf(t, dir).Changes
		if got := saved[len(saved)-1]; got.From != api.AddonFromRemoved || got.AddedAt != want {
			t.Fatalf("saved %+v, want added at %q", got, want)
		}
	}
	fake := newFake()
	applyPending(t, dir, fake, nil)
	if len(fake.changes) != 2 || fake.changes[0][0].AddedAt == nil || *fake.changes[0][0].AddedAt != "2026-11-15T10:00:00Z" ||
		fake.changes[1][0].AddedAt != nil {
		t.Fatalf("changes sent %+v", fake.changes)
	}
}

// goneAdmin counts as atAdmin, then goes away as an Orrby that stops
// between the counts and the erase: its socket is gone.
type goneAdmin struct {
	atAdmin
	dir string
}

func (a goneAdmin) Impact(ctx context.Context, id string) (api.AddonImpact, error) {
	_ = os.Remove(SocketPath(a.dir))
	return a.atAdmin.Impact(ctx, id)
}

// Counted by a running Orrby that stopped before the erase was sent: the
// erase is saved for the start with the state and added_at counted.
func TestEraseCountedThenStoppedKeepsWhatWasCounted(t *testing.T) {
	dir := shortDir(t)
	fake := newFake()
	srv, err := Start(Options{Path: SocketPath(dir), Admin: goneAdmin{atAdmin{fake, api.AddonFromRemoved, "2026-11-16T09:00:00Z"}, dir},
		Lang: "en", Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if code, out, errOut := runAs(dir, "en", nil, "", false, "uninstall", "sample", "--erase", "--confirm", "sample"); code != ExitOK {
		t.Fatalf("erase = %d %q %q", code, out, errOut)
	}
	saved := pendingOf(t, dir).Changes
	if len(saved) != 1 || saved[0].From != api.AddonFromRemoved || saved[0].AddedAt != "2026-11-16T09:00:00Z" || len(fake.changes) != 0 {
		t.Fatalf("saved %+v, sent %+v", saved, fake.changes)
	}
}

// In the file of the changes saved for the start, addedAt goes with an
// erase only, as from does.
func TestPendingAddedAtGoesWithEraseOnly(t *testing.T) {
	bad := fmt.Appendf(nil, `{"v":%d,"changes":[{"op":"uninstall","id":"sample","addedAt":"2026-11-15T10:00:00Z","uid":1,"at":"2026-11-17T10:00:00Z"}]}`, Version)
	if _, err := parsePending(bad); err == nil {
		t.Fatal("addedAt without an erase was read")
	}
	good := fmt.Appendf(nil, `{"v":%d,"changes":[{"op":"uninstall","id":"sample","erase":true,"confirm":"sample","from":"removed","addedAt":"2026-11-15T10:00:00Z","uid":1,"at":"2026-11-17T10:00:00Z"}]}`, Version)
	if _, err := parsePending(good); err != nil {
		t.Fatal(err)
	}
}
