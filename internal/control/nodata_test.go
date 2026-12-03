//go:build linux

package control

import (
	"fmt"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// An erase with nothing to erase (#173): the registry's refusal is answered
// with its own code, and the command says so in the instance's language,
// exit 1.
func TestEraseWithoutDataSaysSo(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"en", "sample has no data to erase: it was never added, or its data is erased already. Nothing was changed.\n"},
		{"fr", "sample n'a pas de données à effacer : il n'a jamais été ajouté, ou ses données sont déjà effacées. Rien n'a été modifié.\n"},
	} {
		s := serve(t, tc.lang, nil)
		s.fake.set(func(f *fakeAdmin) { f.fail = fmt.Errorf("%w: sample", api.ErrAddonNoData) })
		resp := s.srv.do("test", Request{V: Version, Op: OpUninstall, ID: "sample", Erase: true, Confirm: "sample", From: api.AddonFromRemoved})
		if resp.Error == nil || resp.Error.Code != CodeNoData || resp.Error.Message != "There is no data of this component to erase. Nothing was changed." {
			t.Fatalf("%s: answer %+v", tc.lang, resp.Error)
		}
		code, out, errOut := run(s.dir, "", false, "uninstall", "sample", "--erase", "--confirm", "sample")
		if code != ExitFailed || errOut != tc.want || out == "" {
			t.Fatalf("%s: erase = %d %q %q", tc.lang, code, out, errOut)
		}
	}
}
