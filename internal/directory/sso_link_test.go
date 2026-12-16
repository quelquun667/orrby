package directory

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// linkCase is a link that should succeed: the guards' cases break one fact.
func linkCase() (Pending, LinkReturn) {
	sess := SessionPrint([]byte("token-hash-of-alex"))
	stamp := CredentialStamp("$argon2id$alex")
	p := Pending{LinkUser: 7, LinkSession: sess, LinkStamp: stamp}
	return p, LinkReturn{
		Session: sess, SessionUser: 7,
		Account:  &Account{ID: 7, Username: "alex", Source: SourceLDAP},
		Stamp:    stamp,
		Identity: addon.Identity{Issuer: "https://idp.example", Subject: "sub-alex", Allowed: true},
	}
}

func TestDecideLinkGuards(t *testing.T) {
	cases := []struct {
		name string
		edit func(p *Pending, r *LinkReturn)
		want LinkDecision
		why  string
	}{
		{"linked", func(*Pending, *LinkReturn) {}, LinkCreate, ""},
		{"not a link", func(p *Pending, _ *LinkReturn) { p.LinkUser = 0 }, LinkRefuse, LinkRefusedSession},
		{"no session kept", func(p *Pending, _ *LinkReturn) { p.LinkSession = "" }, LinkRefuse, LinkRefusedSession},
		{"no session at all, at the start nor back", func(p *Pending, r *LinkReturn) { p.LinkSession, r.Session = "", "" },
			LinkRefuse, LinkRefusedSession},
		{"no session back (ended or expired)", func(_ *Pending, r *LinkReturn) { r.Session = "" }, LinkRefuse, LinkRefusedSession},
		{"another session back", func(_ *Pending, r *LinkReturn) { r.Session = SessionPrint([]byte("other")) },
			LinkRefuse, LinkRefusedSession},
		{"the same print, another account", func(_ *Pending, r *LinkReturn) { r.SessionUser = 8 },
			LinkRefuse, LinkRefusedSession},
		{"account gone", func(_ *Pending, r *LinkReturn) { r.Account = nil }, LinkRefuse, LinkRefusedDisabled},
		{"account disabled", func(_ *Pending, r *LinkReturn) { r.Account.Disabled = true }, LinkRefuse, LinkRefusedDisabled},
		{"another account read", func(_ *Pending, r *LinkReturn) { r.Account.ID = 8 }, LinkRefuse, LinkRefusedDisabled},
		{"password changed", func(_ *Pending, r *LinkReturn) { r.Stamp = CredentialStamp("$argon2id$new") },
			LinkRefuse, LinkRefusedPassword},
		{"password removed", func(_ *Pending, r *LinkReturn) { r.Stamp = "" }, LinkRefuse, LinkRefusedPassword},
		{"access rule refuses", func(_ *Pending, r *LinkReturn) { r.Identity.Allowed = false }, LinkRefuse, LinkRefusedAccess},
		{"no subject", func(_ *Pending, r *LinkReturn) { r.Identity.Subject = "" }, LinkRefuse, LinkRefusedAccess},
		{"identity of another account", func(_ *Pending, r *LinkReturn) { r.Holder = 8 }, LinkRefuse, LinkRefusedTaken},
		{"identity already this account's", func(_ *Pending, r *LinkReturn) { r.Holder = 7; r.IssuerLinked = true },
			LinkAlready, ""},
		{"account has an identity of the issuer", func(_ *Pending, r *LinkReturn) { r.IssuerLinked = true },
			LinkRefuse, LinkRefusedIssuer},
		// The person is checked before the identity: a session that is not
		// the one that started learns nothing about whose identity it is.
		{"other session and taken identity", func(_ *Pending, r *LinkReturn) { r.Session = "x"; r.Holder = 8 },
			LinkRefuse, LinkRefusedSession},
		{"refused and taken", func(_ *Pending, r *LinkReturn) { r.Identity.Allowed = false; r.Holder = 8 },
			LinkRefuse, LinkRefusedAccess},
		// A directory account has no local password: both stamps are "".
		{"directory account", func(p *Pending, r *LinkReturn) { p.LinkStamp, r.Stamp = "", "" }, LinkCreate, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, r := linkCase()
			c.edit(&p, &r)
			got, why := DecideLink(p, r)
			if got != c.want || why != c.why {
				t.Errorf("DecideLink = %v %q, want %v %q", got, why, c.want, c.why)
			}
		})
	}
}

func TestLinkStartAndUnlinkRefusals(t *testing.T) {
	// An Entra ID account neither links nor unlinks from the account page.
	for _, linked := range []bool{false, true} {
		if got := LinkStartRefusal(SourceLDAP, KindEntra, linked); got != LinkEntraAccount {
			t.Errorf("LinkStartRefusal(entra, %v) = %q", linked, got)
		}
		if got := UnlinkRefusal(SourceLDAP, KindEntra, linked); got != LinkEntraAccount {
			t.Errorf("UnlinkRefusal(entra, %v) = %q", linked, got)
		}
	}
	for _, c := range []struct {
		source       string
		linked       bool
		start, unlnk string
	}{
		{SourceLocal, false, "", LinkNotLinked},
		{SourceLocal, true, LinkAlreadyLinked, ""},
		{SourceLDAP, false, "", LinkNotLinked},
		{SourceLDAP, true, LinkAlreadyLinked, ""},
		{SourceOIDC, false, LinkSSOAccount, LinkSSOAccount},
		{SourceOIDC, true, LinkSSOAccount, LinkSSOAccount},
	} {
		if got := LinkStartRefusal(c.source, KindLDAP, c.linked); got != c.start {
			t.Errorf("LinkStartRefusal(%s, %v) = %q, want %q", c.source, c.linked, got, c.start)
		}
		if got := UnlinkRefusal(c.source, KindLDAP, c.linked); got != c.unlnk {
			t.Errorf("UnlinkRefusal(%s, %v) = %q, want %q", c.source, c.linked, got, c.unlnk)
		}
	}
}

func TestPrintsAndStamps(t *testing.T) {
	if SessionPrint(nil) != "" || CredentialStamp("") != "" {
		t.Error("an empty value has an empty print")
	}
	a, b := SessionPrint([]byte("a")), SessionPrint([]byte("b"))
	if a == b || len(a) != 64 || a == "a" {
		t.Errorf("prints %q %q", a, b)
	}
	if CredentialStamp("h1") == CredentialStamp("h2") || CredentialStamp("h1") == "h1" {
		t.Error("stamps must differ and never be the hash")
	}
}

// A link waits 5 minutes at most, a sign-in 10.
func TestLinkEntryLivesFiveMinutes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewPendingStore(func() time.Time { return now })
	link, _ := s.Put("ip", "ip", Pending{State: "s1", LinkUser: 7, LinkSession: "x"})
	signIn, _ := s.Put("ip", "ip", Pending{State: "s2"})
	now = now.Add(LinkTTL + time.Second)
	if _, ok := s.Take(link, "s1"); ok {
		t.Error("a link entry outlived LinkTTL")
	}
	if p, ok := s.Take(signIn, "s2"); !ok || p.LinkUser != 0 {
		t.Error("a sign-in entry must live PendingTTL")
	}
	if LinkTTL > 5*time.Minute || LinkTTL >= PendingTTL {
		t.Errorf("LinkTTL %v", LinkTTL)
	}
}
