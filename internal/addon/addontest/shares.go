package addontest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// ShareRow is what the fake core keeps of the share of one object: its
// owner and its entries, normalized.
type ShareRow struct {
	Owner   addon.UserID
	Entries []addonshare.Entry
}

// ShareLine is one line the fake core wrote to the journal: Action
// "share.update" (one per Change) or "share.forget" (Count entries).
type ShareLine struct {
	Action   string
	By       addon.UserID
	ObjectID string
	Change   addonshare.Change
	Count    int
}

// sharesAddons is the closed list of the core (addon.SharesAllowed): the
// fake has no manifest, so it reads the addon's id alone.
var sharesAddons = map[string]bool{"calendar": true, "reminders": true}

// Shares returns the fake core's table of shares (1.9.0): addon.ErrNoShares
// for an addon outside the closed list (calendar, reminders), or when
// NoShares is set. It reads and writes SharesRows, Groups, GroupNames,
// DisabledAccounts, Admins, MissingGroups and Closed, and appends to
// ShareJournal. Set and ForgetIn ignore their transaction, on purpose: a
// rollback writes nothing in the real core, not here, so a test that wants
// to show that a cancelled change writes nothing runs against the real core
// (internal/api), not this fake.
func (h *Host) Shares() (addon.Shares, error) {
	if !sharesAddons[h.AddonID] || h.NoShares {
		return nil, addon.ErrNoShares
	}
	return fakeShares{h}, nil
}

type fakeShares struct{ h *Host }

func (s fakeShares) person(id addon.UserID) addonaccess.Person {
	return addonaccess.Person{UserID: int64(id), GroupIDs: slices.Clone(s.h.Groups[id])}
}

// name is the username of an account of Accounts, or the name of a group
// of GroupNames ("" for neither).
func (s fakeShares) name(e addonshare.Entry) (string, bool) {
	if e.Kind == addonshare.KindGroup {
		n, ok := s.h.GroupNames[e.ID]
		return n, ok
	}
	a, ok := s.h.Accounts[addon.UserID(e.ID)]
	return a.Username, ok
}

func (s fakeShares) views(entries []addonshare.Entry) []addon.ShareView {
	out := []addon.ShareView{}
	for _, e := range entries {
		n, ok := s.name(e)
		if !ok {
			continue
		}
		out = append(out, addon.ShareView{Entry: e, Name: n,
			Disabled:         e.Kind == addonshare.KindUser && s.h.DisabledAccounts[addon.UserID(e.ID)],
			DirectoryMissing: e.Kind == addonshare.KindGroup && s.h.MissingGroups[e.ID]})
	}
	return out
}

func (s fakeShares) Set(_ context.Context, _ *sql.Tx, by, owner addon.UserID, objectID string, entries []addonshare.Entry) ([]addon.ShareView, error) {
	n := addonshare.Normalize(entries)
	if err := addonshare.Check(int64(owner), n); err != nil {
		if errors.Is(err, addonshare.ErrTooMany) {
			return nil, fmt.Errorf("%w: %w", addon.ErrShareTooMany, err)
		}
		return nil, fmt.Errorf("%w: %w", addon.ErrShareInvalid, err)
	}
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	row, had := s.h.SharesRows[objectID]
	if had && row.Owner != owner && len(row.Entries) > 0 {
		return nil, addon.ErrShareOwner
	}
	// Accounts first, then groups, as the core: an unknown account and an
	// unknown group in one Set give "users".
	for _, e := range n {
		_, ok := s.name(e)
		kept := slices.ContainsFunc(row.Entries, func(b addonshare.Entry) bool { return b.Kind == e.Kind && b.ID == e.ID })
		if e.Kind == addonshare.KindUser && (!ok || (s.h.DisabledAccounts[addon.UserID(e.ID)] && !kept)) {
			return nil, &addon.ShareUnknown{Field: "users"}
		}
	}
	for _, e := range n {
		if _, ok := s.name(e); e.Kind == addonshare.KindGroup && !ok {
			return nil, &addon.ShareUnknown{Field: "groups"}
		}
	}
	changes := addonshare.Changes(row.Entries, n)
	if len(changes) == 0 {
		return s.views(row.Entries), nil
	}
	if s.h.SharesRows == nil {
		s.h.SharesRows = map[string]ShareRow{}
	}
	if len(n) == 0 {
		delete(s.h.SharesRows, objectID)
	} else {
		s.h.SharesRows[objectID] = ShareRow{Owner: owner, Entries: n}
	}
	for _, c := range changes {
		s.h.ShareJournal = append(s.h.ShareJournal, ShareLine{Action: "share.update", By: by, ObjectID: objectID, Change: c})
	}
	return s.views(n), nil
}

func (s fakeShares) Of(_ context.Context, objectID string) ([]addon.ShareView, error) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	return s.views(s.h.SharesRows[objectID].Entries), nil
}

func (s fakeShares) Reach(_ context.Context, by, owner addon.UserID, entries []addonshare.Entry) (int, error) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	if !s.h.Admins[by] || s.h.DisabledAccounts[by] {
		return 0, addon.ErrShareNotAdmin
	}
	n := 0
	for id := range s.h.Accounts {
		if id == owner || s.h.DisabledAccounts[id] {
			continue
		}
		if addonshare.Decide(int64(owner), entries, s.person(id), true) != addonshare.None {
			n++
		}
	}
	return n, nil
}

func (s fakeShares) SharedWith(_ context.Context, person addon.UserID) ([]addon.SharedObject, error) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	out := []addon.SharedObject{}
	if s.h.Closed[person] {
		return out, nil
	}
	for id, row := range s.h.SharesRows {
		if row.Owner == person {
			continue
		}
		if l := addonshare.Decide(int64(row.Owner), row.Entries, s.person(person), true); l != addonshare.None {
			out = append(out, addon.SharedObject{ObjectID: id, Owner: row.Owner, Level: l})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ObjectID < out[j].ObjectID })
	if len(out) > 1000 {
		out = out[:1000]
	}
	return out, nil
}

func (s fakeShares) LevelOf(ctx context.Context, person, owner addon.UserID, objectID string) (addonshare.Level, error) {
	got, err := s.LevelsOf(ctx, person, map[string]addon.UserID{objectID: owner})
	return got[objectID], err
}

func (s fakeShares) LevelsOf(_ context.Context, person addon.UserID, objects map[string]addon.UserID) (map[string]addonshare.Level, error) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	out := make(map[string]addonshare.Level, len(objects))
	for id, owner := range objects {
		out[id] = addonshare.Decide(int64(owner), s.h.SharesRows[id].Entries, s.person(person), !s.h.Closed[person])
	}
	return out, nil
}

func (s fakeShares) ForgetIn(_ context.Context, _ *sql.Tx, by addon.UserID, objectID string) error {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	row, ok := s.h.SharesRows[objectID]
	if !ok || len(row.Entries) == 0 {
		return nil
	}
	delete(s.h.SharesRows, objectID)
	s.h.ShareJournal = append(s.h.ShareJournal, ShareLine{Action: "share.forget", By: by, ObjectID: objectID, Count: len(row.Entries)})
	return nil
}
