package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/db/store"
)

// AddonAllowed reports whether the account may use the component id (#78):
// true for a server component and for a rule "everyone", without reading
// the groups; otherwise addonaccess.Allowed with the account's groups.
// Exported for addonhost (tasks, calendar sync, SessionAlive). The rule is
// read at each call, never cached: a change holds from the next request. A
// read error is returned, never taken for "allowed".
func (s *Server) AddonAllowed(ctx context.Context, userID int64, id string) (bool, error) {
	if s.addons != nil && s.addons.ForServer(id) {
		return true, nil
	}
	if _, err := s.q.GetAddonAccessRule(ctx, id); errors.Is(err, sql.ErrNoRows) {
		return true, nil
	} else if err != nil {
		return false, fmt.Errorf("access rule of %s: %w", id, err)
	}
	rows, err := s.q.ListAddonAccessEntries(ctx, id)
	if err != nil {
		return false, fmt.Errorf("access rule of %s: %w", id, err)
	}
	rule := addonaccess.Rule{Users: []int64{}, Groups: []int64{}}
	for _, e := range rows {
		switch e.PrincipalType {
		case "user":
			rule.Users = append(rule.Users, e.PrincipalID)
		case "group":
			rule.Groups = append(rule.Groups, e.PrincipalID)
		}
	}
	p := addonaccess.Person{UserID: userID}
	if addonaccess.NeedsGroups(rule, userID) {
		if p.GroupIDs, err = s.q.ListUserGroupIDs(ctx, userID); err != nil {
			return false, fmt.Errorf("groups of account %d: %w", userID, err)
		}
	}
	return addonaccess.Allowed(rule, p), nil
}

// addonGate answers for several components in one request (/auth/me,
// search, links): the rules read once, the groups at most once.
type addonGate struct {
	s      *Server
	userID int64
	rules  map[string]addonaccess.Rule
	groups []int64
	// loaded: groups was read (it may be empty).
	loaded bool
}

// addonGateFor reads every rule once for the account userID.
func (s *Server) addonGateFor(ctx context.Context, userID int64) (addonGate, error) {
	rows, err := s.q.ListAddonAccessRules(ctx)
	if err != nil {
		return addonGate{}, fmt.Errorf("access rules: %w", err)
	}
	return addonGate{s: s, userID: userID, rules: addonAccessFromRows(rows)}, nil
}

// allowed is AddonAllowed for the gate's account, on the rules the gate
// read; the account's groups are read the first time a rule needs them.
func (g *addonGate) allowed(ctx context.Context, id string) (bool, error) {
	if g.s.addons != nil && g.s.addons.ForServer(id) {
		return true, nil
	}
	r, ok := g.rules[id]
	if !ok {
		return true, nil
	}
	if addonaccess.NeedsGroups(r, g.userID) && !g.loaded {
		groups, err := g.s.q.ListUserGroupIDs(ctx, g.userID)
		if err != nil {
			return false, fmt.Errorf("groups of account %d: %w", g.userID, err)
		}
		g.groups, g.loaded = groups, true
	}
	return addonaccess.Allowed(r, addonaccess.Person{UserID: g.userID, GroupIDs: g.groups}), nil
}

// addonAccessFromRows turns the lines of ListAddonAccessRules into the rule
// of each component that has one: a line with no entry is a rule that lets
// nobody in. A component missing from the map is everyone.
func addonAccessFromRows(rows []store.ListAddonAccessRulesRow) map[string]addonaccess.Rule {
	out := map[string]addonaccess.Rule{}
	for _, row := range rows {
		r, ok := out[row.AddonID]
		if !ok {
			r = addonaccess.Rule{Users: []int64{}, Groups: []int64{}}
		}
		if row.PrincipalType.Valid && row.PrincipalID.Valid {
			switch row.PrincipalType.String {
			case "user":
				r.Users = append(r.Users, row.PrincipalID.Int64)
			case "group":
				r.Groups = append(r.Groups, row.PrincipalID.Int64)
			}
		}
		out[row.AddonID] = r
	}
	return out
}
