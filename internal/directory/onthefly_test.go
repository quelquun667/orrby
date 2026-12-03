package directory

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// #329 (composants-2, high): the account a first sign-in creates is never
// an administrator, even when the directory says it is one; the role comes
// from the next sync, which the brake counts. Names it refuses stay refused.
func TestOnTheFlyAccountIsNeverAnAdministrator(t *testing.T) {
	ok := func(u addon.DirectoryUser) addon.VerifyResult {
		return addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true, AdminGroupSet: true, User: &u}
	}
	u, created := OnTheFlyAccount(ok(addon.DirectoryUser{ExternalID: "g-ana", Username: "Ana", Admin: true,
		SID: "S-1-5-21-1-2-3-1104", DisplayName: "Ana"}))
	if !created || u.Admin || u.Username != "ana" || u.SID != "S-1-5-21-1-2-3-1104" || u.DisplayName != "Ana" {
		t.Fatalf("OnTheFlyAccount = %+v, %v; want ana, not an administrator, its fields kept", u, created)
	}
	for name, res := range map[string]addon.VerifyResult{
		"not a member":  {Status: addon.VerifyOK, Active: true, User: &addon.DirectoryUser{ExternalID: "g-1", Username: "ana"}},
		"disabled":      ok(addon.DirectoryUser{ExternalID: "g-1", Username: "ana", Disabled: true}),
		"reserved name": ok(addon.DirectoryUser{ExternalID: "g-1", Username: "admin", Admin: true}),
		"refused name":  ok(addon.DirectoryUser{ExternalID: "g-1", Username: "2nd-line"}),
		"no id":         ok(addon.DirectoryUser{Username: "ana"}),
		"no user":       {Status: addon.VerifyOK, Active: true, Member: true},
	} {
		if u, created := OnTheFlyAccount(res); created {
			t.Errorf("%s: created %+v", name, u)
		}
	}
}
