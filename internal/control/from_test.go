//go:build linux

package control

import (
	"context"
	"log/slog"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// fromAdmin counts as the registry does, with the state it read then.
type fromAdmin struct {
	*fakeAdmin
	from string
}

func (a fromAdmin) Impact(_ context.Context, id string) (api.AddonImpact, error) {
	return api.AddonImpact{ID: id, Counts: []api.AddonImpactCount{}, Warnings: []string{}, From: a.from}, nil
}

// The erase sends the state read with the counts (#173): the registry
// refuses it if the component was added or removed since.
func TestEraseSendsTheStateCounted(t *testing.T) {
	for _, from := range []string{api.AddonFromAdded, api.AddonFromRemoved} {
		dir := shortDir(t)
		fake := newFake()
		srv, err := Start(Options{Path: SocketPath(dir), Admin: fromAdmin{fake, from}, Lang: "en", Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		if code, out, errOut := run(dir, "", false, "uninstall", "sample", "--erase", "--confirm", "sample"); code != ExitOK {
			t.Fatalf("erase = %d %q %q", code, out, errOut)
		}
		srv.Close()
		if len(fake.changes) != 1 || fake.changes[0][0].From == nil || *fake.changes[0][0].From != from {
			t.Fatalf("from %s: changes %+v", from, fake.changes)
		}
	}
}

// Stopped, the erase is saved with the state the start will find it in:
// the database's, then the changes saved before it for the same component.
// An install saved before it that adds the component again sets an
// added_at the command cannot know: that erase is refused, nothing saved.
func TestEraseSavedWithTheStateStored(t *testing.T) {
	dir := shortDir(t)
	const waits = "tasks waits to be added at the next start: its erase cannot be saved for that same start. Start Orrby, then run the command again. Nothing was saved.\n"
	steps := []struct {
		args    []string
		from    string
		refused bool
	}{
		// sample is added in the stopped database, tasks never.
		{[]string{"uninstall", "sample", "--erase", "--confirm", "sample"}, "added", false},
		{[]string{"uninstall", "tasks", "--erase", "--confirm", "tasks"}, "removed", false},
		{[]string{"install", "tasks"}, "", false},
		{[]string{"uninstall", "tasks", "--erase", "--confirm", "tasks"}, "", true},
		{[]string{"uninstall", "tasks"}, "", false},
		{[]string{"uninstall", "tasks", "--erase", "--confirm", "tasks"}, "", true},
		// Once erased (the first change), sample is as never added.
		{[]string{"uninstall", "sample"}, "", false},
		{[]string{"uninstall", "sample", "--erase", "--confirm", "sample"}, "removed", false},
	}
	var want []string
	for _, s := range steps {
		code, out, errOut := runAs(dir, "en", nil, "", false, s.args...)
		if s.refused {
			if code != ExitFailed || errOut != waits {
				t.Fatalf("%v = %d %q %q, want refused", s.args, code, out, errOut)
			}
		} else if code != ExitOK {
			t.Fatalf("%v = %d %q %q", s.args, code, out, errOut)
		} else {
			want = append(want, s.from)
		}
		saved := pendingOf(t, dir).Changes
		if len(saved) != len(want) || saved[len(saved)-1].From != want[len(want)-1] {
			t.Fatalf("%v saved %+v, want from %q", s.args, saved, want[len(want)-1])
		}
	}
	// The start sends each erase with its state.
	fake := newFake()
	applyPending(t, dir, fake, nil)
	if len(fake.changes) != len(want) {
		t.Fatalf("%d changes applied, want %d", len(fake.changes), len(want))
	}
	for i, from := range want {
		got := fake.changes[i][0].From
		if (from == "") != (got == nil) || (got != nil && *got != from) {
			t.Errorf("change %d sent with from %v, want %q", i, got, from)
		}
	}
}

// A plain uninstall kept for the start makes the component "removed" for
// the erase saved after it: that erase carries from "removed", not the
// "added" of the stopped database.
func TestEraseAfterKeptUninstallIsFromRemoved(t *testing.T) {
	dir := shortDir(t)
	// sample is added in the stopped database.
	for _, args := range [][]string{
		{"uninstall", "sample"},
		{"uninstall", "sample", "--erase", "--confirm", "sample"},
	} {
		if code, out, errOut := runAs(dir, "en", nil, "", false, args...); code != ExitOK {
			t.Fatalf("%v = %d %q %q", args, code, out, errOut)
		}
	}
	saved := pendingOf(t, dir).Changes
	if len(saved) != 2 || saved[0].From != "" || saved[1].From != api.AddonFromRemoved {
		t.Fatalf("saved %+v, want the erase from %q", saved, api.AddonFromRemoved)
	}
	fake := newFake()
	applyPending(t, dir, fake, nil)
	if len(fake.changes) != 2 || fake.changes[1][0].From == nil || *fake.changes[1][0].From != api.AddonFromRemoved {
		t.Fatalf("changes applied %+v, want the erase from %q", fake.changes, api.AddonFromRemoved)
	}
}
