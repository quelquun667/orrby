package addonhost

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// forServer marks m ForServer.
func forServer(m addon.Manifest) addon.Manifest {
	m.ForServer = true
	return m
}

// serverPlain serves the server and nobody else: kept.
type serverPlain struct{ *fake }

func (s serverPlain) Manifest() addon.Manifest { return forServer(s.fake.Manifest()) }

// serverSearcher serves the server but searches for people.
type serverSearcher struct{ *fake }

func (s serverSearcher) Manifest() addon.Manifest { return forServer(s.fake.Manifest()) }

func (serverSearcher) Search(context.Context, addon.UserID, string, int) ([]addon.SearchResult, error) {
	return nil, nil
}

// serverLinker serves the server but answers the links of a file.
type serverLinker struct{ *fake }

func (s serverLinker) Manifest() addon.Manifest { return forServer(s.fake.Manifest()) }

func (serverLinker) LinkedObjects(context.Context, addon.UserID, []string) (map[string]addon.LinkedObject, error) {
	return nil, nil
}

// serverSyncer serves the server but is a calendar sync source.
type serverSyncer struct {
	*fake
	*addontest.SyncSource
}

func (s serverSyncer) Manifest() addon.Manifest { return forServer(s.fake.Manifest()) }

// A component marked ForServer has no rule (#78), so one that would reach
// people outside its routes (search, links, calendar sync) is left out of
// the registry; one that does none is kept, and ForServer says so.
func TestRegistryRefusesAServerAddonThatServesPeople(t *testing.T) {
	reg, _ := newRegistry(t, testDB(t),
		serverPlain{&fake{id: "ldap"}},
		serverSearcher{&fake{id: "finder"}},
		serverLinker{&fake{id: "linker"}},
		serverSyncer{&fake{id: "syncer"}, addontest.NewSyncSource(addon.SyncEvents)},
		&fake{id: "notes"},
	)
	for _, id := range []string{"finder", "linker", "syncer"} {
		if reg.byID[id] != nil {
			t.Errorf("%s serves the server but serves people too: kept", id)
		}
		if reg.ForServer(id) {
			t.Errorf("ForServer(%s) of an addon left out: true", id)
		}
	}
	if reg.byID["ldap"] == nil || !reg.ForServer("ldap") {
		t.Errorf("ldap, ForServer and nothing else: kept %v, ForServer %v", reg.byID["ldap"] != nil, reg.ForServer("ldap"))
	}
	if reg.byID["notes"] == nil || reg.ForServer("notes") {
		t.Errorf("notes, for people: kept %v, ForServer %v", reg.byID["notes"] != nil, reg.ForServer("notes"))
	}
	if reg.ForServer("ghost") {
		t.Error("ForServer of an unknown id: true")
	}
}

// CalendarSyncFor gives caldav only the sources of the addons the account
// may use, by the core's rule read at each call (#78); an error, or a core
// that cannot say, gives no source and an error, never every source.
func TestCalendarSyncFor(t *testing.T) {
	database := testDB(t)
	cal := source{&fake{id: "calendar"}, addontest.NewSyncSource(addon.SyncEvents)}
	rem := source{&fake{id: "reminders"}, addontest.NewSyncSource(addon.SyncReminders)}
	caldav := anyFake{fake: &fake{id: "caldav"}, any: []string{"calendar", "reminders"}, caps: []string{addon.CapCalendarSync}}
	probe := &fake{id: "probe"}
	reg := applyRegistry(t, database, t.TempDir(), time.Second, cal, rem, caldav, probe)
	core := &fakeCore{closed: map[int64]map[string]bool{
		2: {"calendar": true},
		3: {"calendar": true, "reminders": true},
		// An account closed to caldav itself: the sources follow the
		// calendar and reminders rules only; caldav's own routes are the
		// guard's.
		4: {"caldav": true},
	}}
	reg.core = core
	mustApply(t, reg, Change{ID: "calendar"}, Change{ID: "reminders"}, Change{ID: "caldav"}, Change{ID: "probe"})
	h := *caldav.host.Load()
	kinds := func(owner addon.UserID) ([]addon.SyncKind, error) {
		got, err := h.CalendarSyncFor(t.Context(), owner)
		var out []addon.SyncKind
		for _, s := range got {
			out = append(out, s.SyncKind())
		}
		return out, err
	}
	both := []addon.SyncKind{addon.SyncEvents, addon.SyncReminders}
	for owner, want := range map[addon.UserID][]addon.SyncKind{
		1: both,
		2: {addon.SyncReminders},
		3: nil,
		4: both,
	} {
		if got, err := kinds(owner); err != nil || !slices.Equal(got, want) {
			t.Errorf("account %d: %v, %v; want %v", owner, got, err, want)
		}
	}
	// The rule is read at each call: opened again, the source comes back.
	delete(core.closed, 2)
	if got, err := kinds(2); err != nil || !slices.Equal(got, both) {
		t.Errorf("account 2 opened again: %v, %v; want %v", got, err, both)
	}
	if got, err := (*probe.host.Load()).CalendarSyncFor(t.Context(), 1); err != nil || len(got) != 0 {
		t.Errorf("an addon not granted the sources: %d, %v", len(got), err)
	}
	core.err = errors.New("disk on fire")
	if got, err := kinds(1); err == nil || got != nil {
		t.Errorf("a read error: %v, %v; want no source and an error", got, err)
	}
	reg.core = struct{ Core }{}
	if got, err := kinds(1); !errors.Is(err, errNoAccessCore) || got != nil {
		t.Errorf("a core without AccessCore: %v, %v; want errNoAccessCore", got, err)
	}
}
