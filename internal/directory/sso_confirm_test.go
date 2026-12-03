package directory

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestDecideConfirm(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	p := Pending{Confirm: true, LinkUser: 7, LinkSession: "s", LinkStamp: "st", LinkStart: start}
	ok := func() LinkReturn {
		a := Account{ID: 7}
		return LinkReturn{Session: "s", SessionUser: 7, Account: &a, Stamp: "st", Holder: 7,
			Identity: addon.Identity{Subject: "sub", Allowed: true, AuthTime: start}}
	}
	if got, why := DecideConfirm(p, ok()); !got || why != "" {
		t.Fatalf("the way through: %v %q", got, why)
	}
	cases := []struct {
		name string
		p    func(*Pending)
		r    func(*LinkReturn)
		want string
	}{
		{"a link, not a confirmation", func(p *Pending) { p.Confirm = false }, nil, LinkRefusedSession},
		{"no session back", nil, func(r *LinkReturn) { r.Session = "" }, LinkRefusedSession},
		{"another session", nil, func(r *LinkReturn) { r.Session = "t" }, LinkRefusedSession},
		{"another account's session", nil, func(r *LinkReturn) { r.SessionUser = 8 }, LinkRefusedSession},
		{"account gone", nil, func(r *LinkReturn) { r.Account = nil }, LinkRefusedDisabled},
		{"account disabled", nil, func(r *LinkReturn) { r.Account.Disabled = true }, LinkRefusedDisabled},
		{"password changed", nil, func(r *LinkReturn) { r.Stamp = "other" }, LinkRefusedPassword},
		{"access rule", nil, func(r *LinkReturn) { r.Identity.Allowed = false }, LinkRefusedAccess},
		{"an old sign-in", nil, func(r *LinkReturn) { r.Identity.AuthTime = start.Add(-LinkAuthSkew - time.Second) }, LinkRefusedStaleLogin},
		{"another account's identity", nil, func(r *LinkReturn) { r.Holder = 8 }, ConfirmRefusedIdentity},
		{"an identity linked to nobody", nil, func(r *LinkReturn) { r.Holder = 0 }, ConfirmRefusedIdentity},
	}
	for _, c := range cases {
		pp, r := p, ok()
		if c.p != nil {
			c.p(&pp)
		}
		if c.r != nil {
			c.r(&r)
		}
		if got, why := DecideConfirm(pp, r); got || why != c.want {
			t.Errorf("%s: %v %q, want refused %q", c.name, got, why, c.want)
		}
	}
	// No auth_time: some providers send none; not refused (noted by the caller).
	r := ok()
	r.Identity.AuthTime = time.Time{}
	if got, _ := DecideConfirm(p, r); !got {
		t.Error("a token without auth_time is refused")
	}
}
