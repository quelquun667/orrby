package addonhost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// kindCore is a core that gives the identity layer of a kind of directory
// and remembers the kinds asked.
type kindCore struct {
	dirCore
	kinds []string
}

func (c *kindCore) DirectoryLayerFor(kind string) addon.Directory {
	c.kinds = append(c.kinds, kind)
	return statusDirectory{countingDirectory{&c.dirCore}}
}

// statusDirectory also reads the SSO status (addon.SSOStatusReader).
type statusDirectory struct{ countingDirectory }

func (statusDirectory) SSOStatus(context.Context) (addon.SSOStatus, error) {
	return addon.SSOStatus{Added: true}, nil
}

// entraSpy is a directory addon that also tells its tenant.
type entraSpy struct{ dirSpy }

func (entraSpy) LinkTenant() (string, string) { return "t1", "https://login.example/t1/v2.0" }

func addonState(t *testing.T, reg *Registry, id string) (api.AddonState, string) {
	t.Helper()
	run := reg.byID[id].cur.Load()
	if run == nil {
		return api.AddonState(-1), "" // never started
	}
	return run.state, run.reason
}

// TestApplyOneDirectory: ldap and entra are never added together, in one
// direction or the other; removing one and adding the other in one plan
// is allowed (owner's decision, 2026-12-15).
func TestApplyOneDirectory(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "ldap")
	reg, _ := newRegistry(t, database, newDirSpy("ldap"), entraSpy{newDirSpy("entra")})
	reg.backups = t.TempDir() // a removal copies the database first
	if err := reg.Boot(t.Context(), &dirCore{}); err != nil {
		t.Fatal(err)
	}
	add := func(id string) api.AddonChange { return api.AddonChange{ID: id, Action: "add"} }
	remove := func(id string) api.AddonChange { return api.AddonChange{ID: id, Action: "remove"} }
	_, err := reg.ApplyChanges(t.Context(), "admin", []api.AddonChange{add("entra")})
	if !errors.Is(err, api.ErrAddonOneDirectory) || !errors.Is(err, ErrTwoDirectories) {
		t.Fatalf("entra added beside ldap: %v", err)
	}
	if st, _ := addonState(t, reg, "entra"); st == api.AddonRunning {
		t.Fatalf("entra after the refusal: %v", st)
	}
	if st, _ := addonState(t, reg, "ldap"); st != api.AddonRunning {
		t.Fatalf("ldap after the refusal: %v", st)
	}
	if _, err := reg.ApplyChanges(t.Context(), "admin", []api.AddonChange{remove("ldap"), add("entra")}); err != nil {
		t.Fatalf("ldap removed and entra added in one plan: %v", err)
	}
	if st, _ := addonState(t, reg, "entra"); st != api.AddonRunning {
		t.Fatalf("entra: %v", st)
	}
	if _, err := reg.ApplyChanges(t.Context(), "admin", []api.AddonChange{add("ldap")}); !errors.Is(err, api.ErrAddonOneDirectory) {
		t.Fatalf("ldap added beside entra: %v", err)
	}
	if st, _ := addonState(t, reg, "ldap"); st == api.AddonRunning {
		t.Fatal("ldap started beside entra")
	}
}

// TestBootOneDirectory: a database where both are added starts ldap (first
// in the order of all.go) and leaves entra in error, one_directory.
func TestBootOneDirectory(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "ldap", "entra")
	reg, _ := newRegistry(t, database, newDirSpy("ldap"), entraSpy{newDirSpy("entra")})
	if err := reg.Boot(t.Context(), &dirCore{}); err != nil {
		t.Fatal(err)
	}
	if st, _ := addonState(t, reg, "ldap"); st != api.AddonRunning {
		t.Fatalf("ldap: %v", st)
	}
	st, reason := addonState(t, reg, "entra")
	if st != api.AddonInError || !strings.HasPrefix(reason, "one_directory") {
		t.Fatalf("entra: %v %q", st, reason)
	}
	if le := lastError(t, database, "entra"); !strings.HasPrefix(le.String, "one_directory") {
		t.Fatalf("entra's last error: %q", le.String)
	}
	if l, _ := reg.EntraLinker(); l != nil {
		t.Fatalf("EntraLinker of an addon in error: %v", l)
	}
}

// TestDirectoryKindOfHost: each addon gets the identity layer of its kind
// of directory; the entra addon reads the SSO status and tells its tenant,
// no other.
func TestDirectoryKindOfHost(t *testing.T) {
	for _, c := range []struct {
		id, kind string
		status   bool
	}{{"entra", addon.DirectoryKindEntra, true}, {"ldap", addon.DirectoryKindLDAP, false}} {
		database := testDB(t)
		markAdded(t, database, c.id)
		spy := entraSpy{newDirSpy(c.id)}
		reg, _ := newRegistry(t, database, spy)
		core := &kindCore{}
		if err := reg.Boot(t.Context(), core); err != nil {
			t.Fatal(err)
		}
		d, err := (*spy.host.Load()).Directory()
		if err != nil {
			t.Fatal(err)
		}
		if len(core.kinds) != 1 || core.kinds[0] != c.kind {
			t.Errorf("%s: layer of %v, want %s", c.id, core.kinds, c.kind)
		}
		sr, ok := d.(addon.SSOStatusReader)
		if !ok {
			t.Fatalf("%s: no SSOStatusReader", c.id)
		}
		if _, err := sr.SSOStatus(t.Context()); (err == nil) != c.status || (err != nil && !errors.Is(err, addon.ErrNoDirectory)) {
			t.Errorf("%s: SSOStatus %v", c.id, err)
		}
		l, ok := reg.EntraLinker()
		if c.status != (ok && l != nil) {
			t.Errorf("%s: EntraLinker %v, %v", c.id, l, ok)
		}
	}
}

// failingRemoval makes the removal of a directory addon fail (its Removed
// hook returns an error) and records the events of the plan in order.
type failingRemoval struct {
	addon.Addon
	fail bool
	log  *[]string
}

func (f failingRemoval) Manifest() addon.Manifest {
	m := f.Addon.Manifest()
	m.Removed = func(context.Context, addon.Host) error {
		*f.log = append(*f.log, "remove "+m.ID)
		if f.fail {
			return errors.New("the removal fails")
		}
		return nil
	}
	return m
}

func (f failingRemoval) Start(ctx context.Context, h addon.Host) error {
	*f.log = append(*f.log, "start "+f.Manifest().ID)
	return f.Addon.Start(ctx, h)
}

// TestApplyRemovesTheOtherDirectoryFirst: in a plan that removes one
// directory and adds the other, the removal comes first, whatever the order
// of the plan, in both directions; when it fails, the other directory is not
// added (owner's decision, 2026-12-15).
func TestApplyRemovesTheOtherDirectoryFirst(t *testing.T) {
	for _, c := range []struct{ from, to string }{{"ldap", "entra"}, {"entra", "ldap"}} {
		for _, fail := range []bool{false, true} {
			t.Run(c.from+"->"+c.to+map[bool]string{false: "", true: " failing"}[fail], func(t *testing.T) {
				database := testDB(t)
				markAdded(t, database, c.from)
				var log []string
				mk := func(id string, fail bool) addon.Addon {
					var a addon.Addon = newDirSpy(id)
					if id == "entra" {
						a = entraSpy{newDirSpy(id)}
					}
					return failingRemoval{Addon: a, fail: fail, log: &log}
				}
				reg, _ := newRegistry(t, database, mk("ldap", c.from == "ldap" && fail), mk("entra", c.from == "entra" && fail))
				reg.backups = t.TempDir()
				if err := reg.Boot(t.Context(), &dirCore{}); err != nil {
					t.Fatal(err)
				}
				log = nil
				// The add is listed first.
				_, err := reg.ApplyChanges(t.Context(), "admin",
					[]api.AddonChange{{ID: c.to, Action: "add"}, {ID: c.from, Action: "remove"}})
				toState, _ := addonState(t, reg, c.to)
				if fail {
					if err == nil {
						t.Fatal("the plan succeeded though the removal failed")
					}
					if toState == api.AddonRunning || slices.Contains(log, "start "+c.to) {
						t.Fatalf("%s started after the failed removal of %s: %v", c.to, c.from, log)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if want := []string{"remove " + c.from, "start " + c.to}; !slices.Equal(log, want) {
					t.Fatalf("events %v, want %v", log, want)
				}
				if toState != api.AddonRunning {
					t.Fatalf("%s: %v", c.to, toState)
				}
			})
		}
	}
}
