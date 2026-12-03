package addonhost

import (
	"context"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// dirCore is a core with an identity layer that counts its calls.
type dirCore struct {
	fakeCore
	calls int
}

func (c *dirCore) DirectoryLayer() addon.Directory { return countingDirectory{c} }

type countingDirectory struct{ c *dirCore }

func (d countingDirectory) ApplySync(context.Context, addon.Snapshot) (addon.SyncReport, error) {
	d.c.calls++
	return addon.SyncReport{}, nil
}

func (d countingDirectory) ReportPasswordPolicy(context.Context, addon.PasswordPolicy) error {
	d.c.calls++
	return nil
}

func (d countingDirectory) ApplyRights(context.Context, addon.UserID, addon.RightsImport) (addon.RightsReport, error) {
	d.c.calls++
	return addon.RightsReport{}, nil
}

func (d countingDirectory) RecordAdminAction(context.Context, addon.DirectoryEvent) error {
	d.c.calls++
	return nil
}

func (d countingDirectory) ResolveSIDs(context.Context, []string) (map[string]addon.Principal, error) {
	d.c.calls++
	return map[string]addon.Principal{}, nil
}

// dirSpy is an addon declaring the directory capability that implements
// both sign-in interfaces, whatever its id.
type dirSpy struct{ *loopSpy }

func (dirSpy) VerifyPassword(context.Context, addon.VerifyRequest) (addon.VerifyResult, error) {
	return addon.VerifyResult{}, nil
}
func (dirSpy) Issuer() string                                          { return "https://idp.example" }
func (dirSpy) Begin(context.Context, addon.LoginStart) (string, error) { return "", nil }
func (dirSpy) Finish(context.Context, addon.LoginFinish) (addon.Identity, error) {
	return addon.Identity{}, nil
}

func newDirSpy(id string) dirSpy {
	return dirSpy{&loopSpy{fake: &fake{id: id}, caps: []string{addon.CapDirectory}}}
}

// The directory layer is cut by addon id (owner's decision, 2026-11-26):
// ldap syncs, reports its rule, reads SIDs and writes its admin actions to
// the journal (RecordAdminAction, ldap only); sso none of them; ntfsimport
// reads SIDs and applies rights, and only it; an addon outside the list gets
// nothing.
func TestHostDirectoryIsScopedByID(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "ntfsimport", "sso", "ldap")
	ntfs, sso, ldap := newDirSpy("ntfsimport"), newDirSpy("sso"), newDirSpy("ldap")
	probe := &loopSpy{fake: &fake{id: "probe"}}
	markAdded(t, database, "probe")
	reg, _ := newRegistry(t, database, ntfs, sso, ldap, probe)
	core := &dirCore{}
	if err := reg.Boot(t.Context(), core); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	calls := func(s *loopSpy) (sync, policy, sids, rights, record error) {
		d, err := (*s.host.Load()).Directory()
		if err != nil {
			return err, err, err, err, err
		}
		_, sync = d.ApplySync(ctx, addon.Snapshot{})
		policy = d.ReportPasswordPolicy(ctx, addon.PasswordPolicy{})
		_, sids = d.ResolveSIDs(ctx, nil)
		_, rights = d.ApplyRights(ctx, 1, addon.RightsImport{DryRun: true})
		record = d.RecordAdminAction(ctx, addon.DirectoryEvent{Action: addon.DirectoryLDAPTested})
		return sync, policy, sids, rights, record
	}
	for _, c := range []struct {
		name                              string
		s                                 *loopSpy
		sync, policy, sid, rights, record bool
	}{
		{"ldap", ldap.loopSpy, true, true, true, false, true},
		{"sso", sso.loopSpy, false, false, false, false, false},
		{"ntfsimport", ntfs.loopSpy, false, false, true, true, false},
		{"probe", probe, false, false, false, false, false},
	} {
		before := core.calls
		sync, policy, sids, rights, record := calls(c.s)
		for _, g := range []struct {
			what string
			err  error
			want bool
		}{{"ApplySync", sync, c.sync}, {"ReportPasswordPolicy", policy, c.policy}, {"ResolveSIDs", sids, c.sid},
			{"ApplyRights", rights, c.rights}, {"RecordAdminAction", record, c.record}} {
			if g.want && g.err != nil {
				t.Errorf("%s %s: %v", c.name, g.what, g.err)
			}
			if !g.want && !errors.Is(g.err, addon.ErrNoDirectory) {
				t.Errorf("%s %s: %v, want ErrNoDirectory", c.name, g.what, g.err)
			}
		}
		want := 0
		for _, ok := range []bool{c.sync, c.policy, c.sid, c.rights, c.record} {
			if ok {
				want++
			}
		}
		if core.calls-before != want {
			t.Errorf("%s reached the core %d times, want %d", c.name, core.calls-before, want)
		}
	}

	// The sign-ins are asked by id, never by the interfaces an addon
	// implements: ntfsimport and sso come first in the order and implement
	// both, yet the passwords go to ldap and the provider to sso.
	v, ok := reg.PasswordVerifier()
	if !ok || v != addon.PasswordVerifier(ldap) {
		t.Errorf("PasswordVerifier = %v, %v; want ldap's", v, ok)
	}
	l, ok := reg.ExternalLogin()
	if !ok || l != addon.ExternalLogin(sso) {
		t.Errorf("ExternalLogin = %v, %v; want sso's", l, ok)
	}
}

// Without ldap nor sso added, neither sign-in is found, even though
// ntfsimport implements both.
func TestRegistrySignInsNeverFromAnotherID(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "ntfsimport")
	reg, _ := newRegistry(t, database, newDirSpy("ntfsimport"))
	if err := reg.Boot(t.Context(), &dirCore{}); err != nil {
		t.Fatal(err)
	}
	if v, ok := reg.PasswordVerifier(); ok || v != nil {
		t.Errorf("PasswordVerifier from ntfsimport: %v, %v", v, ok)
	}
	if l, ok := reg.ExternalLogin(); ok || l != nil {
		t.Errorf("ExternalLogin from ntfsimport: %v, %v", l, ok)
	}
}
