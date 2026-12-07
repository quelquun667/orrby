package api

// #277: the events of the audit log. Each handler that changes something
// calls one of these in its own transaction (internal/audit.Record): the
// change and its line are kept or lost together. The diffs (what changed
// between a thing before and after) are pure functions, tested without a
// database.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/quota"
	"github.com/quelquun667/orrby/internal/sharing"
)

// audit writes ev with q, the caller's transaction, filling in the time,
// the client's address and, unless the event is a sign-in (which names its
// person itself), the signed-in person as the actor. r may be nil (the
// server's own work: a purge).
func (s *Server) audit(ctx context.Context, q *store.Queries, r *http.Request, ev audit.Event) error {
	if ev.At.IsZero() {
		ev.At = s.now()
	}
	if ev.IP == "" {
		if r != nil {
			ev.IP = s.clientIP(r)
		} else {
			ev.IP = clientIPOf(ctx)
		}
	}
	// The session rides in the context too (a handler that passes ctx
	// alone: turning off two-step sign-in, saving the S3 keys).
	if ev.Actor.ID == 0 && ev.Action != audit.AuthLogin && ev.Action != audit.AuthLoginFailed {
		if sess := sessionOf(ctx); sess != nil {
			ev.Actor = actorOf(sess.user)
		}
	}
	return audit.Record(ctx, q, ev)
}

// clientIPKey carries the client's address of a request (noteClientIP), so
// that a line written with the context alone (a tus hook, a handler that
// passes ctx) still has it.
type clientIPKey struct{}

// noteClientIP puts the client's address in the request's context.
func (s *Server) noteClientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), clientIPKey{}, s.clientIP(r))))
	})
}

// clientIPOf is the client's address noteClientIP put in ctx ("" for the
// server's own work).
func clientIPOf(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}

// auditAll writes every event of evs, in order.
func (s *Server) auditAll(ctx context.Context, q *store.Queries, r *http.Request, evs []audit.Event) error {
	for _, ev := range evs {
		if err := s.audit(ctx, q, r, ev); err != nil {
			return err
		}
	}
	return nil
}

// auditAlone writes ev in a transaction of its own, for an answer that
// changes nothing else (a refused sign-in).
func (s *Server) auditAlone(r *http.Request, ev audit.Event) error {
	return s.withTx(r.Context(), func(q *store.Queries) error { return s.audit(r.Context(), q, r, ev) })
}

func actorOf(u store.User) audit.Actor { return audit.Actor{ID: u.ID, Name: u.Username} }

func userTarget(u store.User) audit.Target {
	return audit.Target{Kind: audit.TargetUser, ID: strconv.FormatInt(u.ID, 10), Label: u.Username}
}

func groupTarget(g store.Group) audit.Target {
	return audit.Target{Kind: audit.TargetGroup, ID: strconv.FormatInt(g.ID, 10), Label: g.Name}
}

func spaceEvent(action audit.Action, sp store.Space, details map[string]any) audit.Event {
	return audit.Event{Action: action, Details: details, SpaceID: sp.ID, SpaceName: sp.Name,
		Target: audit.Target{Kind: audit.TargetSpace, ID: strconv.FormatInt(sp.ID, 10), Label: sp.Name}}
}

// short cuts a value to a fact the log takes (audit.MaxDetailString).
func short(v string) string {
	if utf8.RuneCountInString(v) <= audit.MaxDetailString {
		return v
	}
	return string([]rune(v)[:audit.MaxDetailString])
}

// ---- Sign-in ----

// loginFailedEvent is a refused sign-in: under an account's name, that
// account is the actor; under a name no account has, nothing typed is kept
// (it may be a password), only the reason and the address.
func loginFailedEvent(user store.User, exists bool, reason string) audit.Event {
	ev := audit.Event{Action: audit.AuthLoginFailed, Details: map[string]any{"reason": reason}}
	if exists && user.ID != 0 {
		ev.Actor = actorOf(user)
		return ev
	}
	ev.Details["reason"] = audit.ReasonUnknownName
	return ev
}

// loginFailedReason tells why a sign-in under an existing name failed.
func loginFailedReason(user store.User, exists bool) string {
	switch {
	case !exists:
		return audit.ReasonUnknownName
	case user.Disabled:
		return "disabled"
	}
	return "wrong_password"
}

// auditLoginFailed writes a refused sign-in in its own transaction.
func (s *Server) auditLoginFailed(r *http.Request, user store.User, exists bool) error {
	return s.auditAlone(r, loginFailedEvent(user, exists, loginFailedReason(user, exists)))
}

// ---- Settings ----

// settingEvent is a setting changed from old (had: it was set) to value
// (has: it is set now). A secret setting keeps its name only.
func settingEvent(key, old string, had bool, value string, has bool) audit.Event {
	d := map[string]any{"setting": key}
	if !audit.SecretSetting(key) {
		d["old"], d["new"] = nil, nil
		if had {
			d["old"] = short(old)
		}
		if has {
			d["new"] = short(value)
		}
	}
	return audit.Event{Action: audit.SettingUpdate, Details: d,
		Target: audit.Target{Kind: audit.TargetSetting, ID: short(key), Label: short(key)}}
}

// auditSetting writes the change of the setting key to value (removed: it
// goes), read before the write; an unchanged setting writes nothing.
func (s *Server) auditSetting(ctx context.Context, q *store.Queries, r *http.Request, key, value string, removed bool) error {
	old, err := q.GetSetting(ctx, key)
	had := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if had != removed && (removed || old == value) {
		return nil
	}
	return s.audit(ctx, q, r, settingEvent(key, old, had, value, !removed))
}

// ---- Quotas ----

func ptrValue(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func samePtr(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// quotaDetails are the details of a quota changed from old to now, or
// false when nothing changed.
func quotaDetails(old, now quota.Settings) (map[string]any, bool) {
	if samePtr(old.Bytes, now.Bytes) && old.Unlimited == now.Unlimited &&
		samePtr(old.AlertPercent, now.AlertPercent) && old.Mode == now.Mode {
		return nil, false
	}
	d := map[string]any{"old_bytes": ptrValue(old.Bytes), "new_bytes": ptrValue(now.Bytes),
		"unlimited": now.Unlimited, "percent": ptrValue(now.AlertPercent), "mode": nil}
	if now.Mode != "" {
		d["mode"] = string(now.Mode)
	}
	return d, true
}

// ---- Accounts ----

// userAudit is an account as the log compares it: the row and its local
// groups (id: name).
type userAudit struct {
	user   store.User
	groups map[int64]string
	// link is the person's own right to create links (sharing.Setting).
	link string
}

// readLinkPermission reads the right to create links of a person
// (kind "user") or a group ("group"): sharing.SettingDefault when unset.
func readLinkPermission(ctx context.Context, q *store.Queries, kind string, id int64) (string, error) {
	v, err := q.GetLinkPermission(ctx, store.GetLinkPermissionParams{PrincipalKind: kind, PrincipalID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return string(sharing.SettingDefault), nil
	}
	return v, err
}

// linkPermissionDetails are the details of a changed right to create
// links.
func linkPermissionDetails(old, now string) map[string]any {
	return map[string]any{"setting": "link_permission", "old": old, "new": now}
}

func readUserAudit(ctx context.Context, q *store.Queries, u store.User) (userAudit, error) {
	groups, err := q.ListGroupsOfUser(ctx, u.ID)
	if err != nil {
		return userAudit{}, err
	}
	link, err := readLinkPermission(ctx, q, "user", u.ID)
	if err != nil {
		return userAudit{}, err
	}
	a := userAudit{user: u, groups: map[int64]string{}, link: link}
	for _, g := range groups {
		a.groups[g.ID] = g.Name
	}
	return a, nil
}

// auditUserAfter writes what an update changed of the account read in
// before (twoFactorOff: its two-step sign-in was removed).
func (s *Server) auditUserAfter(ctx context.Context, q *store.Queries, r *http.Request, before userAudit, twoFactorOff bool) error {
	u, err := q.GetUserByID(ctx, before.user.ID)
	if err != nil {
		return err
	}
	after, err := readUserAudit(ctx, q, u)
	if err != nil {
		return err
	}
	return s.auditAll(ctx, q, r, userChangeEvents(before, after, twoFactorOff))
}

func roleOf(admin bool) string {
	if admin {
		return "admin"
	}
	return "user"
}

// userChangeEvents are the lines of an account changed from before to
// after: one per change, so that each reads as a sentence.
func userChangeEvents(before, after userAudit, twoFactorOff bool) []audit.Event {
	t := userTarget(after.user)
	var evs []audit.Event
	add := func(a audit.Action, d map[string]any) {
		evs = append(evs, audit.Event{Action: a, Target: t, Details: d})
	}
	if before.user.Disabled != after.user.Disabled {
		add(map[bool]audit.Action{true: audit.UserDisable, false: audit.UserEnable}[after.user.Disabled], nil)
	}
	if before.user.IsAdmin != after.user.IsAdmin {
		add(audit.UserUpdate, map[string]any{"setting": "role",
			"old": roleOf(before.user.IsAdmin), "new": roleOf(after.user.IsAdmin)})
	}
	if before.link != after.link {
		add(audit.UserUpdate, linkPermissionDetails(before.link, after.link))
	}
	if before.user.PasswordHash != after.user.PasswordHash {
		add(audit.UserPasswordReset, nil)
	}
	if twoFactorOff {
		add(audit.AuthTwoFactorOff, nil)
	}
	if d, changed := quotaDetails(quota.UserSettings(before.user), quota.UserSettings(after.user)); changed {
		add(audit.UserQuota, d)
	}
	evs = append(evs, membershipEvents(before.groups, after.groups, func(id int64, name string) audit.Target {
		return groupTarget(store.Group{ID: id, Name: name})
	}, after.user.Username)...)
	return evs
}

// membershipEvents are the group.member_add and group.member_remove lines
// of a person whose groups went from before to after (id: name).
func membershipEvents(before, after map[int64]string, target func(int64, string) audit.Target, member string) []audit.Event {
	var evs []audit.Event
	for _, id := range sortedKeys(after) {
		if _, ok := before[id]; !ok {
			evs = append(evs, audit.Event{Action: audit.GroupMemberAdd, Target: target(id, after[id]),
				Details: map[string]any{"member": member}})
		}
	}
	for _, id := range sortedKeys(before) {
		if _, ok := after[id]; !ok {
			evs = append(evs, audit.Event{Action: audit.GroupMemberRemove, Target: target(id, before[id]),
				Details: map[string]any{"member": member}})
		}
	}
	return evs
}

func sortedKeys[V any](m map[int64]V) []int64 {
	keys := make([]int64, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// ---- Groups ----

// groupAudit is a group as the log compares it: the row (zero ID: not yet
// created) and its members (id: username).
type groupAudit struct {
	group   store.Group
	members map[int64]string
	// link is the group's right to create links (sharing.Setting).
	link string
}

// readGroupAudit reads the group id (0: none yet).
func readGroupAudit(ctx context.Context, q *store.Queries, id int64) (groupAudit, error) {
	a := groupAudit{members: map[int64]string{}, link: string(sharing.SettingDefault)}
	if id == 0 {
		return a, nil
	}
	link, err := readLinkPermission(ctx, q, "group", id)
	if err != nil {
		return a, err
	}
	a.link = link
	g, err := q.GetGroup(ctx, id)
	if err != nil {
		return a, err
	}
	rows, err := q.ListGroupMembers(ctx, id)
	if err != nil {
		return a, err
	}
	a.group = g
	for _, m := range rows {
		a.members[m.ID] = m.Username
	}
	return a, nil
}

// auditGroupSaved writes what saveGroup changed of before in the group id.
func (s *Server) auditGroupSaved(ctx context.Context, q *store.Queries, r *http.Request, before groupAudit, id int64) error {
	after, err := readGroupAudit(ctx, q, id)
	if err != nil {
		return err
	}
	return s.auditAll(ctx, q, r, groupChangeEvents(before, after))
}

// groupChangeEvents are the lines of a group changed from before (zero ID:
// created) to after.
func groupChangeEvents(before, after groupAudit) []audit.Event {
	t := groupTarget(after.group)
	var evs []audit.Event
	switch {
	case before.group.ID == 0:
		evs = append(evs, audit.Event{Action: audit.GroupCreate, Target: t, Details: map[string]any{"name": after.group.Name}})
	case before.group.Name != after.group.Name:
		evs = append(evs, audit.Event{Action: audit.GroupRename, Target: t,
			Details: map[string]any{"old_name": before.group.Name, "new_name": after.group.Name}})
	}
	if d, changed := quotaDetails(quota.GroupOf(before.group).Settings, quota.GroupOf(after.group).Settings); changed {
		evs = append(evs, audit.Event{Action: audit.GroupQuota, Target: t, Details: d})
	}
	if before.link != after.link {
		evs = append(evs, audit.Event{Action: audit.GroupUpdate, Target: t, Details: linkPermissionDetails(before.link, after.link)})
	}
	for _, id := range sortedKeys(after.members) {
		if _, ok := before.members[id]; !ok {
			evs = append(evs, audit.Event{Action: audit.GroupMemberAdd, Target: t, Details: map[string]any{"member": after.members[id]}})
		}
	}
	for _, id := range sortedKeys(before.members) {
		if _, ok := after.members[id]; !ok {
			evs = append(evs, audit.Event{Action: audit.GroupMemberRemove, Target: t, Details: map[string]any{"member": before.members[id]}})
		}
	}
	return evs
}

// ---- Access entries (a team space's root, a folder) ----

// aclKey names a person or a group of an access entry.
type aclKey struct {
	group bool
	id    int64
}

// aclLevels reads access entries as levels by principal.
func aclLevels(rows []store.AclEntry) map[aclKey]string {
	m := make(map[aclKey]string, len(rows))
	for _, e := range rows {
		m[aclKey{group: e.PrincipalType == "group", id: e.PrincipalID}] = e.Level
	}
	return m
}

// entryLevels reads access entries of a request as levels by principal.
func entryLevels(entries []access.Entry) map[aclKey]string {
	m := make(map[aclKey]string, len(entries))
	for _, e := range entries {
		m[aclKey{group: e.Type == access.Group, id: e.ID}] = e.Level.String()
	}
	return m
}

// aclChanges are the details of each principal whose level went from
// before to after: old_level absent when added, new_level null when
// removed; group or member names the principal (pn).
func aclChanges(before, after map[aclKey]string, pn principalNames) []map[string]any {
	keys := make([]aclKey, 0, len(before)+len(after))
	for k := range before {
		keys = append(keys, k)
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b aclKey) int {
		if a.group != b.group {
			if a.group {
				return -1
			}
			return 1
		}
		return int(a.id - b.id)
	})
	var out []map[string]any
	for _, k := range keys {
		old, had := before[k]
		now, has := after[k]
		if had && has && old == now {
			continue
		}
		d := map[string]any{}
		if k.group {
			d["group"] = short(pn.groups[k.id])
		} else {
			d["member"] = short(pn.users[k.id])
		}
		if had {
			d["old_level"] = old
		}
		d["new_level"] = nil
		if has {
			d["new_level"] = now
		}
		out = append(out, d)
	}
	return out
}

// ---- Team spaces ----

// spaceAudit is a team space as the log compares it (zero ID: not yet
// created).
type spaceAudit struct {
	space store.Space
	root  map[aclKey]string
}

func readSpaceAudit(ctx context.Context, q *store.Queries, id int64) (spaceAudit, error) {
	a := spaceAudit{root: map[aclKey]string{}}
	if id == 0 {
		return a, nil
	}
	sp, err := q.GetSpaceAny(ctx, id)
	if err != nil {
		return a, err
	}
	rows, err := q.ListSpaceRootACL(ctx, id)
	if err != nil {
		return a, err
	}
	a.space, a.root = sp, aclLevels(rows)
	return a, nil
}

// auditSpaceSaved writes what saveTeamSpace changed of before in the
// space id.
func (s *Server) auditSpaceSaved(ctx context.Context, q *store.Queries, r *http.Request, before spaceAudit, id int64) error {
	after, err := readSpaceAudit(ctx, q, id)
	if err != nil {
		return err
	}
	pn, err := loadPrincipalNames(ctx, q)
	if err != nil {
		return err
	}
	return s.auditAll(ctx, q, r, spaceChangeEvents(before, after, pn))
}

// spaceChangeEvents are the lines of a team space changed from before to
// after.
func spaceChangeEvents(before, after spaceAudit, pn principalNames) []audit.Event {
	sp := after.space
	var evs []audit.Event
	switch {
	case before.space.ID == 0:
		evs = append(evs, spaceEvent(audit.SpaceCreate, sp, map[string]any{"name": sp.Name}))
	case before.space.Name != sp.Name:
		evs = append(evs, spaceEvent(audit.SpaceRename, sp, map[string]any{"old_name": before.space.Name, "new_name": sp.Name}))
	}
	if d, changed := quotaDetails(quota.SpaceSettings(before.space), quota.SpaceSettings(sp)); changed {
		evs = append(evs, spaceEvent(audit.SpaceQuota, sp, d))
	}
	for _, d := range aclChanges(before.root, after.root, pn) {
		evs = append(evs, spaceEvent(audit.SpaceAccess, sp, d))
	}
	return evs
}

// auditSpace writes action (delete, restore) on the team space sp.
func (s *Server) auditSpace(ctx context.Context, q *store.Queries, r *http.Request, action audit.Action, sp store.Space) error {
	return s.audit(ctx, q, r, spaceEvent(action, sp, nil))
}

// ---- A folder's access ----

// nodeAccessEvents are the lines of a folder's access changed: each entry,
// then the inheritance and the "hidden without access" flag.
func nodeAccessEvents(n store.Node, sp store.Space, before, after map[aclKey]string, inherit, hidden bool, pn principalNames) []audit.Event {
	ev := func(d map[string]any) audit.Event {
		return audit.Event{Action: audit.NodeAccess, Details: d, SpaceID: sp.ID, SpaceName: sp.Name,
			Target: audit.Target{Kind: audit.TargetNode, ID: n.ID, Label: n.Name}}
	}
	var evs []audit.Event
	for _, d := range aclChanges(before, after, pn) {
		evs = append(evs, ev(d))
	}
	if n.InheritAcl != inherit {
		evs = append(evs, ev(map[string]any{"kind": "inherit", "enabled": inherit}))
	}
	if n.HiddenWithoutAccess != hidden {
		evs = append(evs, ev(map[string]any{"kind": "hidden", "enabled": hidden}))
	}
	return evs
}

// auditNodeAccess writes what PUT /nodes/{id}/access changed of na (its
// entries and flags as they were) to entries, inherit and hidden.
func (s *Server) auditNodeAccess(ctx context.Context, q *store.Queries, r *http.Request, na nodeAccess, entries []access.Entry, inherit, hidden bool) error {
	before, err := q.ListNodeACL(ctx, store.ListNodeACLParams{SpaceID: na.Node.SpaceID,
		NodeID: sql.NullString{String: na.Node.ID, Valid: true}})
	if err != nil {
		return err
	}
	pn, err := loadPrincipalNames(ctx, q)
	if err != nil {
		return err
	}
	return s.auditAll(ctx, q, r, nodeAccessEvents(na.Node, na.Parent.Space, aclLevels(before), entryLevels(entries), inherit, hidden, pn))
}

// ---- Tokens ----

func tokenEvent(action audit.Action, t store.ApiToken, owner string) audit.Event {
	d := map[string]any{"scope": t.Scope}
	if owner != "" {
		d["member"] = owner
	}
	return audit.Event{Action: action, Details: d,
		Target: audit.Target{Kind: audit.TargetToken, ID: strconv.FormatInt(t.ID, 10), Label: short(t.Name)}}
}

// revokeTokenAudited runs revoke (one row or none) in a transaction and
// writes token.revoke when a token went; the owner is named when it is not
// the caller (an administrator revoking someone's token).
func (s *Server) revokeTokenAudited(r *http.Request, id int64, revoke func(q *store.Queries) (int64, error)) (int64, error) {
	var n int64
	err := s.withSQLTx(r.Context(), func(tx *sql.Tx, q *store.Queries) error {
		var err error
		if n, err = revoke(q); err != nil || n == 0 {
			return err
		}
		// The token's requests in flight end with it (#352).
		if err := s.gate.AccountChanged(r.Context(), tx, inflight.Scope{TokenID: id}); err != nil {
			return err
		}
		rows, err := q.ListAPITokens(r.Context())
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.ID != id {
				continue
			}
			owner := row.Username
			if sess := currentSession(r); sess != nil && sess.user.ID == row.UserID {
				owner = ""
			}
			return s.audit(r.Context(), q, r, tokenEvent(audit.TokenRevoke, store.ApiToken{ID: row.ID, Name: row.Name, Scope: row.Scope}, owner))
		}
		return nil
	})
	return n, err
}

// ---- Links ----

// auditLink writes action on the link row; its label is the shared item's
// name.
func (s *Server) auditLink(ctx context.Context, q *store.Queries, r *http.Request, action audit.Action, row store.ShareLink) error {
	label := ""
	if n, err := q.GetNode(ctx, row.NodeID); err == nil {
		label = n.Name
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return s.audit(ctx, q, r, audit.Event{Action: action, Details: map[string]any{"kind": row.Kind},
		Target: audit.Target{Kind: audit.TargetLink, ID: strconv.FormatInt(row.ID, 10), Label: label}})
}

// ---- Storage, mounted spaces, components ----

// auditMountSaved writes action (add, update) on the mounted space id, read
// before the change in before (a zero spaceAudit for an added one): its
// line, with its old and new names when renamed, then one space.access line
// per access entry changed, as for a team space.
func (s *Server) auditMountSaved(ctx context.Context, q *store.Queries, r *http.Request, action audit.Action, before spaceAudit, id int64) error {
	after, err := readSpaceAudit(ctx, q, id)
	if err != nil {
		return err
	}
	pn, err := loadPrincipalNames(ctx, q)
	if err != nil {
		return err
	}
	return s.auditAll(ctx, q, r, mountChangeEvents(action, before, after, pn))
}

// mountChangeEvents are the lines of a mounted space changed from before
// (zero ID: added) to after.
func mountChangeEvents(action audit.Action, before, after spaceAudit, pn principalNames) []audit.Event {
	ev := mountEvent(action, after.space)
	if before.space.ID != 0 && before.space.Name != after.space.Name {
		ev.Details["old_name"], ev.Details["new_name"] = before.space.Name, after.space.Name
	}
	evs := []audit.Event{ev}
	for _, d := range aclChanges(before.root, after.root, pn) {
		evs = append(evs, spaceEvent(audit.SpaceAccess, after.space, d))
	}
	return evs
}

func mountEvent(action audit.Action, sp store.Space) audit.Event {
	return audit.Event{Action: action, Details: map[string]any{"name": sp.Name, "read_only": sp.ReadOnly},
		Target: audit.Target{Kind: audit.TargetMount, ID: strconv.FormatInt(sp.ID, 10), Label: sp.Name}}
}

func storageEvent(kind string) audit.Event {
	return audit.Event{Action: audit.StorageUpdate, Details: map[string]any{"kind": kind},
		Target: audit.Target{Kind: audit.TargetStorage, ID: kind, Label: kind}}
}

func addonEvent(action audit.Action, id string, details map[string]any) audit.Event {
	return audit.Event{Action: action, Details: details, Target: audit.Target{Kind: audit.TargetAddon, ID: short(id), Label: short(id)}}
}

// ---- Who can use a component (#78) ----

// accessAllowedSide is the side of an addon.access line where the account
// or group is in the rule (audit.accessAllowed).
const accessAllowedSide = "allowed"

// addonAccessDetails are the details of one addon.access line: the mode
// ({"kind": "everyone", "old": bool, "new": bool}), or an entry let in or
// left out ({"kind": "group", "group": name} or {"kind": "user", "member":
// name}, with "old" and "new" "allowed" or null), the principal named as
// aclChanges names it. Pure.
func addonAccessDetails(c addonaccess.Change, pn principalNames) map[string]any {
	if c.Kind == addonaccess.KindEveryone {
		return map[string]any{"kind": c.Kind, "old": c.Old, "new": c.New}
	}
	side := func(in bool) any {
		if in {
			return accessAllowedSide
		}
		return nil
	}
	d := map[string]any{"kind": c.Kind, "old": side(c.Old), "new": side(c.New)}
	if c.Kind == addonaccess.KindGroup {
		d["group"] = short(pn.groups[c.ID])
	} else {
		d["member"] = short(pn.users[c.ID])
	}
	return d
}

// addonAccessEvents are the addon.access lines of the component id, one
// per change, in the order of addonaccess.Changes (the mode, then the
// groups, then the accounts, each by id).
func addonAccessEvents(id string, changes []addonaccess.Change, pn principalNames) []audit.Event {
	evs := make([]audit.Event, 0, len(changes))
	for _, c := range changes {
		evs = append(evs, addonEvent(audit.AddonAccess, id, addonAccessDetails(c, pn)))
	}
	return evs
}

// ---- Refused uploads ----

// Reasons of upload.refused.
const (
	refusedQuota    = "quota"
	refusedFileType = "file_type"
)

// refusedReason tells whether err refuses an upload for a quota or a file
// type rule ("" otherwise).
func refusedReason(err error) string {
	var ae *apiError
	if !errors.As(err, &ae) {
		return ""
	}
	switch ae.code {
	case errQuotaExceeded.code:
		return refusedQuota
	case errFileTypeBlocked.code:
		return refusedFileType
	}
	return ""
}

// refusedUpload is an upload refused by a quota or a file type rule.
type refusedUpload struct {
	// user sends it; for a drop link's visitor, link is set instead.
	user store.User
	link *linkView
	sp   store.Space
	name string
	size int64
}

// refusedUploadEvent is the upload.refused line of u, refused for reason
// (owner's decisions, 2026-11-25):
//   - a drop link's visitor is nobody signed in: no actor, the link as the
//     target (the line never reads as its creator's);
//   - in a personal space, the file's extension only, never its name: the
//     administrators do not see what a personal space holds. In a team or
//     a mounted space, the name too.
func refusedUploadEvent(u refusedUpload, reason string) audit.Event {
	d := map[string]any{"reason": reason, "bytes": u.size, "kind": short(strings.ToLower(path.Ext(u.name)))}
	if u.sp.ID != 0 && !u.sp.OwnerID.Valid {
		d["name"] = short(u.name)
	}
	ev := audit.Event{Action: audit.UploadRefused, Details: d}
	switch {
	case u.link != nil:
		label := ""
		if u.link.item != nil {
			label = u.link.item.Name
		}
		ev.Target = audit.Target{Kind: audit.TargetLink, ID: strconv.FormatInt(u.link.row.ID, 10), Label: label}
	case u.user.ID != 0:
		ev.Actor = actorOf(u.user)
	}
	if u.sp.ID != 0 {
		ev.SpaceID, ev.SpaceName = u.sp.ID, u.sp.Name
	}
	return ev
}

// noteRefused writes upload.refused when err refuses u for a quota or a
// file type rule, so that the Quotas page counts them, with the client's
// address of the request. The upload is refused anyway: a failure to write
// is logged.
func (s *Server) noteRefused(ctx context.Context, u refusedUpload, err error) {
	reason := refusedReason(err)
	if reason == "" {
		return
	}
	ev := refusedUploadEvent(u, reason)
	ev.At, ev.IP = s.now(), clientIPOf(ctx)
	// Written even when the request's session ended meanwhile: it records
	// a refusal (#352).
	wctx := inflight.Cleanup(ctx)
	werr := s.withTx(wctx, func(q *store.Queries) error { return audit.Record(wctx, q, ev) })
	if werr != nil {
		s.logger.ErrorContext(ctx, "audit: write a refused upload", "error", werr.Error())
	}
}

// noteRefusedUpload is noteRefused for the upload of name (size bytes) by
// user into sp.
func (s *Server) noteRefusedUpload(ctx context.Context, user store.User, sp store.Space, name string, size int64, err error) {
	s.noteRefused(ctx, refusedUpload{user: user, sp: sp, name: name, size: size}, err)
}

// noteRefusedFinish is noteRefused for a finish refused by the quota: the
// space is read again from target (none if it cannot be read); a drop
// link's visitor is told by the context.
func (s *Server) noteRefusedFinish(ctx context.Context, user store.User, target uploadTarget, size int64, err error) {
	if refusedReason(err) == "" {
		return
	}
	sp, gerr := s.q.GetSpace(ctx, target.SpaceID)
	if gerr != nil {
		sp = store.Space{}
	}
	u := refusedUpload{user: user, sp: sp, name: target.Name, size: size}
	if link := dropOf(ctx); link != nil {
		u.user, u.link = store.User{}, link
	}
	s.noteRefused(ctx, u, err)
}

// refusedUploads30d counts the uploads refused these 30 days, by a quota
// and by a file type rule.
func (s *Server) refusedUploads30d(ctx context.Context) (quotaN, fileTypeN int64, err error) {
	since := s.now().AddDate(0, 0, -30).Unix()
	count := func(reason string) (int64, error) {
		return s.q.CountAuditReasonSince(ctx, store.CountAuditReasonSinceParams{
			Area: audit.UploadRefused.Area(), Action: string(audit.UploadRefused), SinceAt: since, Reason: reason})
	}
	if quotaN, err = count(refusedQuota); err != nil {
		return 0, 0, fmt.Errorf("count refused uploads: %w", err)
	}
	if fileTypeN, err = count(refusedFileType); err != nil {
		return 0, 0, fmt.Errorf("count refused uploads: %w", err)
	}
	return quotaN, fileTypeN, nil
}

// addonChangeEvents are the lines of the components added or removed
// (details.mode "erase" when its data went too).
func addonChangeEvents(changes []AddonChange) []audit.Event {
	var evs []audit.Event
	for _, c := range changes {
		switch c.Action {
		case "add":
			evs = append(evs, addonEvent(audit.AddonAdd, c.ID, nil))
		case "remove":
			d := map[string]any{"mode": "keep"}
			if c.Data != nil && *c.Data == "erase" {
				d["mode"] = "erase"
			}
			evs = append(evs, addonEvent(audit.AddonRemove, c.ID, d))
		}
	}
	return evs
}

// addonSettingsEvents are the lines of a component's settings saved: the
// names of the settings that changed, never their values (one may be a
// secret). before and after are the stored settings around the save; a
// setting sent with the value it already had leaves no line.
func addonSettingsEvents(id string, obj map[string]json.RawMessage, before, after json.RawMessage) []audit.Event {
	var was, now map[string]json.RawMessage
	_ = json.Unmarshal(before, &was)
	_ = json.Unmarshal(after, &now)
	names := make([]string, 0, len(obj))
	for k := range obj {
		if sameJSON(was[k], now[k]) {
			continue
		}
		names = append(names, k)
	}
	slices.Sort(names)
	evs := make([]audit.Event, 0, len(names))
	for _, k := range names {
		evs = append(evs, addonEvent(audit.AddonUpdate, id, map[string]any{"setting": short(k)}))
	}
	return evs
}

// sameJSON tells if two JSON values are the same value (spaces and the
// order of keys aside); two absent values are the same.
func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// auditAloneAll writes evs in a transaction of their own, for a change
// made elsewhere (the components' manager, the vault): a failure is
// logged, as the change is done.
func (s *Server) auditAloneAll(r *http.Request, evs []audit.Event) {
	if len(evs) == 0 {
		return
	}
	// The change is done: its line is written even when the request's
	// session ended meanwhile (#352).
	ctx := inflight.Cleanup(r.Context())
	err := s.withTx(ctx, func(q *store.Queries) error { return s.auditAll(ctx, q, r, evs) })
	if err != nil {
		s.logger.ErrorContext(ctx, "audit: write", "error", err.Error())
	}
}

func fileTypeEvent(action audit.Action, scope, kind, pattern, effect string) audit.Event {
	return audit.Event{Action: action, Details: map[string]any{"scope": scope, "kind": kind, "pattern": short(pattern), "effect": effect},
		Target: audit.Target{Kind: audit.TargetSetting, ID: "file_types", Label: "file_types"}}
}

// setSettingAudited writes the setting key and its line in one
// transaction (PATCH /admin/settings).
func (s *Server) setSettingAudited(r *http.Request, key, value string) error {
	return s.withTx(r.Context(), func(q *store.Queries) error {
		if err := s.auditSetting(r.Context(), q, r, key, value, false); err != nil {
			return err
		}
		return q.SetSetting(r.Context(), store.SetSettingParams{Key: key, Value: value})
	})
}

// userIDTarget names an account by its id alone (its name is not at hand).
func userIDTarget(id int64) audit.Target {
	return audit.Target{Kind: audit.TargetUser, ID: strconv.FormatInt(id, 10)}
}
