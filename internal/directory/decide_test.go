package directory

import (
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestVerified(t *testing.T) {
	// An LDAP answer never signs in an Entra ID account, even one with the
	// same external id.
	{
		ok := addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true,
			User: &addon.DirectoryUser{ExternalID: "g-1"}}
		if !Verified(ok, &Account{Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-1"}) {
			t.Error("an LDAP account refused")
		}
		if Verified(ok, &Account{Source: SourceLDAP, Kind: KindEntra, ExternalID: "g-1"}) {
			t.Error("an Entra ID account signed in by an LDAP answer")
		}
	}
	good := func() addon.VerifyResult {
		return addon.VerifyResult{Status: addon.VerifyOK, Active: true, Member: true,
			User: &addon.DirectoryUser{ExternalID: "g-lou", Username: "lou"}}
	}
	lou := Account{Source: SourceLDAP, Kind: KindLDAP, ExternalID: "g-lou"}
	if !Verified(good(), nil) || !Verified(good(), &lou) {
		t.Fatal("a complete ok is refused")
	}
	for _, c := range []struct {
		name string
		edit func(*addon.VerifyResult, *Account)
	}{
		{"wrong", func(r *addon.VerifyResult, _ *Account) { r.Status = addon.VerifyWrong }},
		{"no user", func(r *addon.VerifyResult, _ *Account) { r.User = nil }},
		{"no external id", func(r *addon.VerifyResult, _ *Account) { r.User.ExternalID = "" }},
		{"disabled in the directory", func(r *addon.VerifyResult, _ *Account) { r.User.Disabled = true }},
		{"not active", func(r *addon.VerifyResult, _ *Account) { r.Active = false }},
		{"not a member", func(r *addon.VerifyResult, _ *Account) { r.Member = false }},
		{"another person", func(r *addon.VerifyResult, _ *Account) { r.User.ExternalID = "g-sam" }},
		{"disabled in Orrby", func(_ *addon.VerifyResult, a *Account) { a.Disabled = true }},
		{"a local account", func(_ *addon.VerifyResult, a *Account) { a.Source = SourceLocal }},
	} {
		r, a := good(), lou
		c.edit(&r, &a)
		if Verified(r, &a) {
			t.Errorf("%s: signs in", c.name)
		}
	}
}

func TestSameIssuer(t *testing.T) {
	for _, c := range []struct {
		want, got string
		ok        bool
	}{
		{"https://idp.example", "https://idp.example", true},
		{"https://idp.example", "https://idp.example/", false},
		{"https://idp.example", "https://idp.example.evil", false},
		{"https://idp.example/realm", "https://idp.example", false},
		{"", "", false},
	} {
		if SameIssuer(c.want, c.got) != c.ok {
			t.Errorf("SameIssuer(%q, %q) != %v", c.want, c.got, c.ok)
		}
	}
}

func TestRefusalFor(t *testing.T) {
	for _, c := range []struct {
		name                          string
		dirAccount, unavailable, down bool
		want                          Refusal
	}{
		{"a directory account, the directory silent", true, true, true, RefuseUnavailableFree},
		{"an unknown name, the directory silent", false, true, true, RefuseUnavailable},
		{"a local account, the directory down", false, false, true, RefuseUnavailable},
		{"a directory account's wrong password", true, false, false, RefuseWrong},
		{"a local account's wrong password", false, false, false, RefuseWrong},
	} {
		if got := RefusalFor(c.dirAccount, c.unavailable, c.down); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestHeldStore(t *testing.T) {
	var s HeldStore
	if _, found, _ := s.Take(time.Unix(1, 0)); found {
		t.Fatal("an empty store holds a sync")
	}
	s.Set(&HeldSync{At: time.Unix(5, 0)})
	if _, found, same := s.Take(time.Unix(4, 0)); !found || same {
		t.Fatal("another date took the held sync")
	}
	if _, found, same := s.Take(time.Unix(5, 0)); !found || !same {
		t.Fatal("the held sync is not taken")
	}
	if _, ok := s.Get(); ok {
		t.Fatal("a taken sync is still held")
	}
}
