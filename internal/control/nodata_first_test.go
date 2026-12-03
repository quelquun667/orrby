//go:build linux

package control

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// noDataAdmin counts a component with nothing left to erase.
type noDataAdmin struct{ *fakeAdmin }

func (noDataAdmin) Impact(_ context.Context, id string) (api.AddonImpact, error) {
	return api.AddonImpact{ID: id, Counts: []api.AddonImpactCount{}, Warnings: []string{},
		From: api.AddonFromRemoved, NoData: true}, nil
}

// Nothing left to erase (#173): the command says so right after the
// counts, before it asks for the name, exit 1, and sends nothing.
func TestEraseWithoutDataRefusedBeforeTheName(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"en", "sample has no data to erase: it was never added, or its data is erased already. Nothing was changed.\n"},
		{"fr", "sample n'a pas de données à effacer : il n'a jamais été ajouté, ou ses données sont déjà effacées. Rien n'a été modifié.\n"},
	} {
		dir := shortDir(t)
		fake := newFake()
		srv, err := Start(Options{Path: SocketPath(dir), Admin: noDataAdmin{fake}, Lang: tc.lang, Logger: slog.New(slog.DiscardHandler)})
		if err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"uninstall", "sample", "--erase"},
			{"uninstall", "sample", "--erase", "--confirm", "sample"},
		} {
			code, out, errOut := run(dir, "sample\n", true, args...)
			if code != ExitFailed || errOut != tc.want || out == "" || strings.Contains(errOut, "sample:") {
				t.Fatalf("%s %v = %d %q %q", tc.lang, args, code, out, errOut)
			}
		}
		srv.Close()
		if len(fake.changes) != 0 {
			t.Fatalf("%s: changes sent %+v", tc.lang, fake.changes)
		}
	}
}
