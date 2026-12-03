package sso

import (
	"context"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/sso/ssotest"
)

// The option "the accounts linked to single sign-on no longer sign in with
// a password" (#325): off by default and when stored settings lack it, a
// boolean only, and told by a running addon only.
func TestLinkedNoPasswordSetting(t *testing.T) {
	for raw, want := range map[string]bool{
		``:                           false,
		`{}`:                         false,
		`{"linkedNoPassword":false}`: false,
		`{"linkedNoPassword":true}`:  true,
	} {
		s, err := ParseSettings([]byte(raw))
		if err != nil || s.LinkedNoPassword != want {
			t.Errorf("%q: %v, %v; want %v", raw, s.LinkedNoPassword, err, want)
		}
	}
	for _, raw := range []string{`{"linkedNoPassword":"yes"}`, `{"linkedNoPassword":1}`} {
		if _, err := ParseSettings([]byte(raw)); !hasKey(err, keyUnknown) {
			t.Errorf("%s: %v, want %s", raw, err, keyUnknown)
		}
	}

	p := ssotest.New(t)
	a, _ := started(t, p, nil)
	if a.LinkedNoPassword() {
		t.Error("the option is on by default")
	}
	apply(t, a, p, func(s map[string]any) { s["linkedNoPassword"] = true })
	if !a.LinkedNoPassword() {
		t.Error("the option set is not told")
	}
	if err := a.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.LinkedNoPassword() {
		t.Error("a stopped addon tells the option")
	}
}
