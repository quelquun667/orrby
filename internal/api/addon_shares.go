package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/addonshare"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The core behind Host.Shares (1.9.0): the table addon_shares, what a person
// shares of a component's objects (a calendar, a list of reminders). The
// decisions are addonshare's; these methods read and write the rows, and
// the journal. A reading error is returned, never "allowed": the component
// answers 500.

// Levels of a share as stored in addon_shares.level.
const (
	shareRead = "read"
	shareEdit = "edit"
)

func shareLevelOf(s string) addonshare.Level {
	switch s {
	case shareRead:
		return addonshare.Read
	case shareEdit:
		return addonshare.Edit
	}
	return addonshare.None
}

func shareLevelName(l addonshare.Level) any {
	switch l {
	case addonshare.Read:
		return shareRead
	case addonshare.Edit:
		return shareEdit
	}
	return nil
}

// shareCheckError turns a refusal of addonshare.Check into the contract's.
func shareCheckError(err error) error {
	if errors.Is(err, addonshare.ErrTooMany) {
		return fmt.Errorf("%w: %w", addon.ErrShareTooMany, err)
	}
	return fmt.Errorf("%w: %w", addon.ErrShareInvalid, err)
}

func shareEntries(rows []store.ListAddonSharesRow) []addonshare.Entry {
	out := make([]addonshare.Entry, 0, len(rows))
	for _, r := range rows {
		out = append(out, addonshare.Entry{Kind: r.PrincipalType, ID: r.PrincipalID, Level: shareLevelOf(r.Level)})
	}
	return out
}

func shareViews(rows []store.ListAddonSharesRow) []addon.ShareView {
	out := make([]addon.ShareView, 0, len(rows))
	for _, r := range rows {
		if r.Name == "" { // the principal is gone: never shown as an empty name
			continue
		}
		out = append(out, addon.ShareView{
			Entry:            addonshare.Entry{Kind: r.PrincipalType, ID: r.PrincipalID, Level: shareLevelOf(r.Level)},
			Name:             r.Name,
			Disabled:         r.Disabled,
			DirectoryMissing: r.DirectoryMissingSince.Valid,
		})
	}
	return out
}

// shareEvent is one line of share.update or share.forget: target the
// component, the object named by its id only (its name is personal data).
func shareEvent(action audit.Action, addonID string, actor audit.Actor, details map[string]any) audit.Event {
	ev := addonEvent(action, addonID, details)
	ev.Actor = actor
	return ev
}

// shareActor is the account by, read in q: a request made with a token has
// no session, so the line names its actor from the component's word.
func shareActor(ctx context.Context, q *store.Queries, by int64) (audit.Actor, error) {
	u, err := q.GetUserByID(ctx, by)
	if errors.Is(err, sql.ErrNoRows) {
		return audit.Actor{}, nil
	}
	if err != nil {
		return audit.Actor{}, fmt.Errorf("account %d: %w", by, err)
	}
	return actorOf(u), nil
}

// ShareSet replaces the entries of objectID (addon.Shares.Set).
func (s *Server) ShareSet(ctx context.Context, tx *sql.Tx, addonID string, by, owner int64, objectID string,
	entries []addonshare.Entry) ([]addon.ShareView, error) {
	n := addonshare.Normalize(entries)
	if err := addonshare.Check(owner, n); err != nil {
		return nil, shareCheckError(err)
	}
	q := s.q.WithTx(tx)
	key := store.ListAddonSharesParams{AddonID: addonID, ObjectID: objectID}
	stored, err := q.GetAddonShareOwner(ctx, store.GetAddonShareOwnerParams(key))
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("owner of the share of %s %s: %w", addonID, objectID, err)
	case stored != owner:
		return nil, addon.ErrShareOwner
	}
	rows, err := q.ListAddonShares(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("share of %s %s: %w", addonID, objectID, err)
	}
	before := shareEntries(rows)
	names, err := s.sharePrincipals(ctx, q, n, before)
	if err != nil {
		return nil, err
	}
	for _, r := range rows { // the names of the entries removed, for the journal
		if r.Name != "" {
			names.put(r.PrincipalType, r.PrincipalID, r.Name)
		}
	}
	changes := addonshare.Changes(before, n)
	if len(changes) == 0 {
		return shareViews(rows), nil
	}
	if _, err := q.DeleteAddonShares(ctx, store.DeleteAddonSharesParams(key)); err != nil {
		return nil, fmt.Errorf("clear the share of %s %s: %w", addonID, objectID, err)
	}
	now := s.now().UnixMilli()
	for _, e := range n {
		if err := q.InsertAddonShare(ctx, store.InsertAddonShareParams{
			AddonID: addonID, ObjectID: objectID, OwnerID: owner,
			PrincipalType: e.Kind, PrincipalID: e.ID, Level: shareLevelName(e.Level).(string), CreatedAt: now,
		}); err != nil {
			return nil, fmt.Errorf("write the share of %s %s: %w", addonID, objectID, err)
		}
	}
	actor, err := shareActor(ctx, q, by)
	if err != nil {
		return nil, err
	}
	for _, c := range changes {
		d := map[string]any{"target": short(objectID), "kind": c.Kind, "old": shareLevelName(c.Old), "new": shareLevelName(c.New)}
		if c.Kind == addonshare.KindGroup {
			d["group"] = short(names.get(c.Kind, c.ID))
		} else {
			d["member"] = short(names.get(c.Kind, c.ID))
		}
		if err := s.audit(ctx, q, nil, shareEvent(audit.ShareUpdate, addonID, actor, d)); err != nil {
			return nil, err
		}
	}
	if rows, err = q.ListAddonShares(ctx, key); err != nil {
		return nil, fmt.Errorf("share of %s %s: %w", addonID, objectID, err)
	}
	return shareViews(rows), nil
}

// principalNameSet is the names of the accounts and groups of a share.
type principalNameSet map[string]map[int64]string

func (p principalNameSet) put(kind string, id int64, name string) {
	if p[kind] == nil {
		p[kind] = map[int64]string{}
	}
	p[kind][id] = name
}

func (p principalNameSet) get(kind string, id int64) string { return p[kind][id] }

// sharePrincipals checks that every account and group of entries exists,
// and returns their names. An account turned off is refused unless it was
// already among before (it stays, shown as such): /principals never lists
// one, so a new entry for it can only be typed by hand.
func (s *Server) sharePrincipals(ctx context.Context, q *store.Queries, entries, before []addonshare.Entry) (principalNameSet, error) {
	var users, groups []int64
	for _, e := range entries {
		if e.Kind == addonshare.KindGroup {
			groups = append(groups, e.ID)
		} else {
			users = append(users, e.ID)
		}
	}
	names := principalNameSet{}
	if len(users) > 0 {
		found, err := q.ListAddonAccessUsers(ctx, users)
		if err != nil {
			return nil, fmt.Errorf("accounts of a share: %w", err)
		}
		for _, u := range found {
			kept := slices.ContainsFunc(before, func(b addonshare.Entry) bool { return b.Kind == addonshare.KindUser && b.ID == u.ID })
			if u.Disabled && !kept {
				continue
			}
			names.put(addonshare.KindUser, u.ID, u.Username)
		}
		if len(names[addonshare.KindUser]) != len(users) {
			return nil, &addon.ShareUnknown{Field: "users"}
		}
	}
	if len(groups) > 0 {
		found, err := q.ListAddonAccessGroups(ctx, groups)
		if err != nil {
			return nil, fmt.Errorf("groups of a share: %w", err)
		}
		for _, g := range found {
			names.put(addonshare.KindGroup, g.ID, g.Name)
		}
		if len(names[addonshare.KindGroup]) != len(groups) {
			return nil, &addon.ShareUnknown{Field: "groups"}
		}
	}
	return names, nil
}

// ShareOf returns the entries of objectID with their names (addon.Shares.Of).
func (s *Server) ShareOf(ctx context.Context, addonID, objectID string) ([]addon.ShareView, error) {
	rows, err := s.q.ListAddonShares(ctx, store.ListAddonSharesParams{AddonID: addonID, ObjectID: objectID})
	if err != nil {
		return nil, fmt.Errorf("share of %s %s: %w", addonID, objectID, err)
	}
	return shareViews(rows), nil
}

// ShareReach counts the distinct enabled accounts entries let in, owner
// left out (addon.Shares.Reach). S9: only for an active administrator, and
// a request made with a token never is one (RequestPerson drops the flag).
func (s *Server) ShareReach(ctx context.Context, by, owner int64, entries []addonshare.Entry) (int, error) {
	who, err := s.q.GetUserByID(ctx, by)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("account %d: %w", by, err)
	}
	if err != nil || who.Disabled || !RequestPerson(ctx, who).IsAdmin {
		return 0, addon.ErrShareNotAdmin
	}
	var users, groups []int64
	for _, e := range addonshare.Normalize(entries) {
		if e.ID <= 0 || (e.Level != addonshare.Read && e.Level != addonshare.Edit) {
			continue
		}
		switch {
		case e.Kind == addonshare.KindGroup:
			groups = append(groups, e.ID)
		case e.Kind == addonshare.KindUser && e.ID != owner:
			users = append(users, e.ID)
		}
	}
	if len(users) == 0 && len(groups) == 0 {
		return 0, nil
	}
	n, err := s.q.CountAddonAccessPeople(ctx, store.CountAddonAccessPeopleParams{UserIds: users, GroupIds: groups})
	if err != nil {
		return 0, fmt.Errorf("count the people of a share: %w", err)
	}
	// The owner, enabled and in one of the groups, was counted: left out.
	if len(groups) > 0 {
		mine, err := s.q.ListUserGroupIDs(ctx, owner)
		if err != nil {
			return 0, fmt.Errorf("groups of account %d: %w", owner, err)
		}
		if slices.ContainsFunc(mine, func(g int64) bool { return slices.Contains(groups, g) }) {
			u, err := s.q.GetUserByID(ctx, owner)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return 0, fmt.Errorf("account %d: %w", owner, err)
			}
			if err == nil && !u.Disabled {
				n--
			}
		}
	}
	return int(n), nil
}

// SharedWith returns the objects of addonID shared with person, empty when
// the component is closed to person (addon.Shares.SharedWith).
func (s *Server) SharedWith(ctx context.Context, addonID string, person int64) ([]addon.SharedObject, error) {
	allowed, err := s.AddonAllowed(ctx, person, addonID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return []addon.SharedObject{}, nil
	}
	rows, err := s.q.SharedWithUser(ctx, store.SharedWithUserParams{AddonID: addonID, UserID: person})
	if err != nil {
		return nil, fmt.Errorf("shared with account %d: %w", person, err)
	}
	out := make([]addon.SharedObject, 0, len(rows))
	for _, r := range rows {
		l := addonshare.Read
		if r.ShareRank >= 2 {
			l = addonshare.Edit
		}
		out = append(out, addon.SharedObject{ObjectID: r.ObjectID, Owner: addon.UserID(r.OwnerID), Level: l})
	}
	return out, nil
}

// ShareLevelOf is addonshare.Decide for person and objectID owned by owner
// (addon.Shares.LevelOf).
func (s *Server) ShareLevelOf(ctx context.Context, addonID string, person, owner int64, objectID string) (addonshare.Level, error) {
	got, err := s.ShareLevelsOf(ctx, addonID, person, map[string]int64{objectID: owner})
	if err != nil {
		return addonshare.None, err
	}
	return got[objectID], nil
}

// ShareLevelsOf is ShareLevelOf for several objects: the rule of the
// component and person's groups read once (addon.Shares.LevelsOf).
func (s *Server) ShareLevelsOf(ctx context.Context, addonID string, person int64, objects map[string]int64) (map[string]addonshare.Level, error) {
	out := make(map[string]addonshare.Level, len(objects))
	if person <= 0 || len(objects) == 0 {
		for id := range objects {
			out[id] = addonshare.None
		}
		return out, nil
	}
	allowed, err := s.AddonAllowed(ctx, person, addonID)
	if err != nil {
		return nil, err
	}
	p := addonaccess.Person{UserID: person}
	groupsRead := false
	for id, owner := range objects {
		var entries []addonshare.Entry
		if allowed && owner != person && owner > 0 {
			rows, err := s.q.ListAddonShares(ctx, store.ListAddonSharesParams{AddonID: addonID, ObjectID: id})
			if err != nil {
				return nil, fmt.Errorf("share of %s %s: %w", addonID, id, err)
			}
			entries = shareEntries(rows)
			if !groupsRead && slices.ContainsFunc(entries, func(e addonshare.Entry) bool { return e.Kind == addonshare.KindGroup }) {
				if p.GroupIDs, err = s.q.ListUserGroupIDs(ctx, person); err != nil {
					return nil, fmt.Errorf("groups of account %d: %w", person, err)
				}
				groupsRead = true
			}
		}
		out[id] = addonshare.Decide(owner, entries, p, allowed)
	}
	return out, nil
}

// ShareForgetIn deletes the entries of objectID in tx and writes one
// share.forget line when there were some (addon.Shares.ForgetIn).
func (s *Server) ShareForgetIn(ctx context.Context, tx *sql.Tx, addonID string, by int64, objectID string) error {
	q := s.q.WithTx(tx)
	n, err := q.DeleteAddonShares(ctx, store.DeleteAddonSharesParams{AddonID: addonID, ObjectID: objectID})
	if err != nil {
		return fmt.Errorf("forget the share of %s %s: %w", addonID, objectID, err)
	}
	if n == 0 {
		return nil
	}
	actor, err := shareActor(ctx, q, by)
	if err != nil {
		return err
	}
	return s.audit(ctx, q, nil, shareEvent(audit.ShareForget, addonID, actor,
		map[string]any{"target": short(objectID), "count": n}))
}
