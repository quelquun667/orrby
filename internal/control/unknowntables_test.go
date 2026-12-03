//go:build linux

package control

import (
	"fmt"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/api"
)

// An erase refused because the database holds tables named like the
// component's that it does not own is answered with its own code, as the
// admin API does (addon_unknown_tables), not as an internal error; the
// command says so in the instance's language, exit 1.
func TestEraseWithUnknownTablesSaysSo(t *testing.T) {
	for _, tc := range []struct{ lang, want string }{
		{"en", "The database holds tables named like those of sample that it does not own"},
		{"fr", "La base contient des tables nommées comme celles de sample qui ne lui appartiennent pas"},
	} {
		s := serve(t, tc.lang, nil)
		s.fake.set(func(f *fakeAdmin) { f.fail = fmt.Errorf("%w: a_sample_old", api.ErrAddonUnknownTables) })
		resp := s.srv.do("test", Request{V: Version, Op: OpUninstall, ID: "sample", Erase: true, Confirm: "sample", From: api.AddonFromRemoved})
		if resp.Error == nil || resp.Error.Code != CodeUnknownTables {
			t.Fatalf("%s: answer %+v, want code %q", tc.lang, resp.Error, CodeUnknownTables)
		}
		code, _, errOut := run(s.dir, "", false, "uninstall", "sample", "--erase", "--confirm", "sample")
		if code != ExitFailed || !strings.HasPrefix(errOut, tc.want) || !strings.HasSuffix(errOut, "\n") {
			t.Fatalf("%s: erase = %d %q", tc.lang, code, errOut)
		}
	}
}
