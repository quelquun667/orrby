package directory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	accts "github.com/quelquun667/orrby/internal/accounts"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

// DisableAccount disables account id, by ByAdmin or ByDirectory, and cuts
// what it had open: its sessions end and its API tokens are revoked. Its
// public links stop answering while it is disabled (the visitor's side
// reads the owner's state). Its files, spaces, rights and quota stay. The
// one path for an administrator (api/admin.go) and for the sync: the two
// never diverge. Run it inside the caller's transaction, which gate tracks:
// the requests in flight in the account's name end with it (#329).
func DisableAccount(ctx context.Context, gate *inflight.Gate, tx *sql.Tx, id int64, by string, now time.Time) error {
	q := store.New(tx)
	if err := gate.EndSessions(ctx, tx, inflight.Scope{UserID: id, Tokens: true}); err != nil {
		return fmt.Errorf("end the sessions of account %d: %w", id, err)
	}
	if _, err := q.SetUserDisabledBy(ctx, store.SetUserDisabledByParams{
		Disabled: true, DisabledBy: sql.NullString{String: by, Valid: true}, ID: id,
	}); err != nil {
		return fmt.Errorf("disable account %d: %w", id, err)
	}
	if _, err := q.RevokeAPITokensOfUser(ctx, store.RevokeAPITokensOfUserParams{
		RevokedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, UserID: id,
	}); err != nil {
		return fmt.Errorf("revoke the tokens of account %d: %w", id, err)
	}
	return nil
}

// EnableAccount enables account id again and forgets who disabled it.
func EnableAccount(ctx context.Context, q *store.Queries, id int64) error {
	if _, err := q.SetUserDisabledBy(ctx, store.SetUserDisabledByParams{Disabled: false, ID: id}); err != nil {
		return fmt.Errorf("enable account %d: %w", id, err)
	}
	return nil
}

// AccountOf is a decision's view of u.
func AccountOf(u store.User) Account {
	return Account{ID: u.ID, Username: u.Username, Source: u.Source, ExternalID: u.ExternalID.String,
		IsAdmin: u.IsAdmin, Disabled: u.Disabled, DisabledBy: u.DisabledBy.String,
		MissingSince: u.DirectoryMissingSince.Int64, HasPassword: u.PasswordHash.Valid, Kind: u.DirectoryKind}
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// sidFor is the directory_sid to write for row self (0: a new row) of
// table ("users" or "groups") when the directory gives it sid. A SID that
// another row already carries (an account gone from the directory, or one
// whose SID moves to another in the same sync) would break the unique
// index and fail the whole sync: holder is then that row, and keep the
// row's current SID (NULL for a new row). The caller makes a new entry a
// conflict and keeps an existing one's SID; the next sync, once the other
// row lets the SID go, writes it.
func sidFor(ctx context.Context, tx *sql.Tx, table string, sid string, self int64) (keep sql.NullString, holder int64, err error) {
	if sid == "" {
		return sql.NullString{}, 0, nil
	}
	q := `SELECT id FROM users WHERE directory_sid = ? AND id <> ?`
	cur := `SELECT directory_sid FROM users WHERE id = ?`
	if table == "groups" {
		q = `SELECT id FROM groups WHERE directory_sid = ? AND id <> ?`
		cur = `SELECT directory_sid FROM groups WHERE id = ?`
	}
	err = tx.QueryRowContext(ctx, q, sid, self).Scan(&holder)
	if errors.Is(err, sql.ErrNoRows) {
		return nullString(sid), 0, nil
	}
	if err != nil {
		return sql.NullString{}, 0, fmt.Errorf("check the SID of %s %d: %w", table, self, err)
	}
	if self != 0 {
		if err := tx.QueryRowContext(ctx, cur, self).Scan(&keep); err != nil {
			return sql.NullString{}, 0, fmt.Errorf("read the SID of %s %d: %w", table, self, err)
		}
	}
	return keep, holder, nil
}

// CreateAccount creates in tx the directory account of u, one Create of a
// sync plan or OnTheFlyAccount's: the one path of a sync and of a first
// sign-in (#329), so the two never diverge. When another account already
// carries u's SID (one gone from the directory, kept disabled), nothing is
// created and conflict is u "To link" with that account, for the caller to
// record: the unique index would otherwise fail the sync, or answer 500 to
// every sign-in. The personal space and the journal are the caller's.
func CreateAccount(ctx context.Context, tx *sql.Tx, kind string, u addon.DirectoryUser, now time.Time) (id int64, conflict *Conflict, err error) {
	_, holder, err := sidFor(ctx, tx, "users", u.SID, 0)
	if err != nil {
		return 0, nil, err
	}
	if holder != 0 {
		return 0, &Conflict{Kind: "user", ExternalID: u.ExternalID, WantedName: u.Username, LocalID: holder,
			Guest: u.Guest, Origin: u.Origin}, nil
	}
	id, err = store.New(tx).CreateDirectoryUser(ctx, store.CreateDirectoryUserParams{
		Username: u.Username, IsAdmin: u.Admin, ExternalID: nullString(u.ExternalID),
		DisplayName: nullString(u.DisplayName), Email: nullString(u.Email), DirectorySid: nullString(u.SID),
		DirectorySeenAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, DirectoryKind: kind,
	})
	if err != nil {
		return 0, nil, fmt.Errorf("create the account of %s: %w", u.ExternalID, err)
	}
	return id, nil, nil
}

// RecordConflict writes c, a directory account or group "To link", found
// at at.
func RecordConflict(ctx context.Context, q *store.Queries, kind string, c Conflict, at int64) error {
	if err := q.UpsertDirectoryConflict(ctx, store.UpsertDirectoryConflictParams{
		Kind: c.Kind, Source: SourceLDAP, ExternalID: c.ExternalID, WantedName: c.WantedName,
		LocalID: sql.NullInt64{Int64: c.LocalID, Valid: c.LocalID != 0}, FoundAt: at,
		DirectoryKind: kind, Guest: boolInt(c.Guest), Origin: c.Origin,
	}); err != nil {
		return fmt.Errorf("record the conflict of %s: %w", c.ExternalID, err)
	}
	return nil
}

// Apply runs one sync: it reads Orrby's accounts and groups, plans the
// changes (PlanSync), holds them when the brake says so (HoldReasons)
// unless force (an administrator's "Apply anyway", by the core's route
// only), and otherwise applies them in tx, the caller's write transaction
// (BEGIN IMMEDIATE), with one audit line per account created, disabled,
// enabled again, made an administrator or no longer one. A held sync
// writes nothing.
func Apply(ctx context.Context, gate *inflight.Gate, tx *sql.Tx, kind string, snap addon.Snapshot, now time.Time, force bool) (addon.SyncReport, error) {
	q := store.New(tx)
	// The first Entra ID sync, or the first of another tenant, is held as a
	// preview (owner's decision, 2026-12-15); LDAP never is.
	first := false
	if kind == KindEntra {
		appliedAt, err := setting(ctx, q, FirstAppliedSetting)
		if err != nil {
			return addon.SyncReport{}, err
		}
		tenant, err := setting(ctx, q, FirstAppliedTenantSetting)
		if err != nil {
			return addon.SyncReport{}, err
		}
		first = IsFirstEntra(appliedAt, tenant, snap.TenantID)
	}
	rows, err := q.ListSyncAccounts(ctx)
	if err != nil {
		return addon.SyncReport{}, fmt.Errorf("read the accounts: %w", err)
	}
	accounts := make([]Account, 0, len(rows))
	enabled := 0
	byID := map[int64]Account{}
	for _, r := range rows {
		a := Account{ID: r.ID, Username: r.Username, Source: r.Source, ExternalID: r.ExternalID.String,
			IsAdmin: r.IsAdmin, Disabled: r.Disabled, DisabledBy: r.DisabledBy.String,
			MissingSince: r.DirectoryMissingSince.Int64, HasPassword: r.PasswordHash.Valid, Kind: r.DirectoryKind}
		accounts = append(accounts, a)
		byID[a.ID] = a
		if a.OfKind(kind) && !a.Disabled {
			enabled++
		}
	}
	groups, err := readGroups(ctx, tx, kind)
	if err != nil {
		return addon.SyncReport{}, err
	}
	conflicts, err := q.ListDirectoryConflicts(ctx)
	if err != nil {
		return addon.SyncReport{}, fmt.Errorf("read the conflicts: %w", err)
	}
	ignored := map[string]bool{}
	for _, c := range conflicts {
		if c.Kind == "user" && c.Source == SourceLDAP && c.DirectoryKind == kind && c.IgnoredAt.Valid {
			ignored[c.ExternalID] = true
		}
	}
	at := now.Unix()
	recent, err := recentChanges(ctx, tx, at)
	if err != nil {
		return addon.SyncReport{}, err
	}
	p := PlanSync(kind, snap, accounts, groups, ignored)
	granted, revoked := AdminChanges(p)
	rep := addon.SyncReport{WouldDisable: len(p.Disable), Rejected: p.Rejected, AdminsGranted: granted,
		AdminsRevoked: revoked, MembersRemoved: len(p.MembersOut)}
	if reasons := HoldReasons(p, enabled, recent, first); len(reasons) > 0 && !force {
		rep.Held, rep.HeldFor = true, reasons
		// What applying it would create, nothing written: the administrator
		// who checks before applying sees the accounts, the names "To link"
		// and the groups (a first Entra ID sync above all).
		if err := previewCreates(ctx, tx, p, &rep); err != nil {
			return addon.SyncReport{}, err
		}
		return rep, nil
	}
	if kind == KindEntra {
		// Written with the sync it applies, in the same transaction.
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: FirstAppliedSetting, Value: strconv.FormatInt(now.Unix(), 10)}); err != nil {
			return addon.SyncReport{}, fmt.Errorf("record the first Entra ID sync: %w", err)
		}
		if err := q.SetSetting(ctx, store.SetSettingParams{Key: FirstAppliedTenantSetting, Value: snap.TenantID}); err != nil {
			return addon.SyncReport{}, fmt.Errorf("record the first Entra ID sync's tenant: %w", err)
		}
	}
	rep.WouldDisable = 0
	rep.Missing, rep.Conflicts, rep.Disabled, rep.Reenabled = len(p.Missing), len(p.Conflicts), len(p.Disable), len(p.Reenable)
	rep.AdminsGranted = len(p.GrantAdmin) // the new ones are added once created
	seen := sql.NullInt64{Int64: at, Valid: true}
	userIDs := map[string]int64{}
	record := func(action audit.Action, id int64, name string) error {
		return audit.Record(ctx, q, audit.Event{At: now, Action: action,
			Target: audit.Target{Kind: audit.TargetUser, ID: strconv.FormatInt(id, 10), Label: name}})
	}
	personal, err := accts.HasPersonalSpaces(ctx, q)
	if err != nil {
		return addon.SyncReport{}, fmt.Errorf("read the storage mode: %w", err)
	}
	for _, u := range p.Create {
		id, conflict, err := CreateAccount(ctx, tx, kind, u, now)
		if err != nil {
			return addon.SyncReport{}, err
		}
		if conflict != nil {
			// Its SID is another account's: listed "To link", never created.
			p.Conflicts = append(p.Conflicts, *conflict)
			rep.Conflicts++
			continue
		}
		userIDs[u.ExternalID] = id
		if personal {
			// Its personal space, as a local account's (accts.AfterCreate).
			if err := accts.CreatePersonalSpace(ctx, q, id, u.Username, now); err != nil {
				return addon.SyncReport{}, fmt.Errorf("create the space of %s: %w", u.ExternalID, err)
			}
		}
		if err := record(audit.UserCreate, id, u.Username); err != nil {
			return addon.SyncReport{}, err
		}
		if u.Admin {
			if err := record(audit.DirectoryAdminGranted, id, u.Username); err != nil {
				return addon.SyncReport{}, err
			}
			rep.AdminsGranted++
		}
		rep.Created++
	}
	for _, up := range p.Update {
		cur := byID[up.ID]
		userIDs[up.User.ExternalID] = up.ID
		sid, _, err := sidFor(ctx, tx, "users", up.User.SID, up.ID)
		if err != nil {
			return addon.SyncReport{}, err
		}
		// An administrator the directory demotes: the requests in flight
		// the role let in end; the person's others go on (#329, #352).
		if cur.IsAdmin && !up.Admin {
			if err := gate.AccountChanged(ctx, tx, inflight.Scope{UserID: up.ID, AdminOnly: true}); err != nil {
				return addon.SyncReport{}, err
			}
		}
		if _, err := q.UpdateDirectoryUser(ctx, store.UpdateDirectoryUserParams{
			Username: up.Username, IsAdmin: up.Admin, DisplayName: nullString(up.User.DisplayName),
			Email: nullString(up.User.Email), DirectorySid: sid, DirectorySeenAt: seen, ID: up.ID, DirectoryKind: kind,
		}); err != nil {
			return addon.SyncReport{}, fmt.Errorf("update account %d: %w", up.ID, err)
		}
		if cur.Username != up.Username || cur.IsAdmin != up.Admin {
			rep.Updated++
		}
		if cur.IsAdmin != up.Admin {
			action := audit.DirectoryAdminRevoked
			if up.Admin {
				action = audit.DirectoryAdminGranted
			}
			if err := record(action, up.ID, up.Username); err != nil {
				return addon.SyncReport{}, err
			}
		}
	}
	for _, id := range p.Missing {
		if _, err := q.MarkDirectoryMissing(ctx, store.MarkDirectoryMissingParams{
			DirectoryMissingSince: seen, ID: id, DirectoryKind: kind,
		}); err != nil {
			return addon.SyncReport{}, fmt.Errorf("mark account %d missing: %w", id, err)
		}
	}
	for _, id := range p.Disable {
		if err := DisableAccount(ctx, gate, tx, id, ByDirectory, now); err != nil {
			return addon.SyncReport{}, err
		}
		if err := record(audit.UserDisable, id, byID[id].Username); err != nil {
			return addon.SyncReport{}, err
		}
	}
	for _, id := range p.Reenable {
		if err := EnableAccount(ctx, q, id); err != nil {
			return addon.SyncReport{}, err
		}
		if err := record(audit.UserEnable, id, byID[id].Username); err != nil {
			return addon.SyncReport{}, err
		}
	}
	for ext := range userIDs {
		if err := q.DeleteResolvedConflicts(ctx, store.DeleteResolvedConflictsParams{Source: SourceLDAP, ExternalID: ext, DirectoryKind: kind}); err != nil {
			return addon.SyncReport{}, fmt.Errorf("clear the conflicts of %s: %w", ext, err)
		}
	}
	for _, c := range p.Conflicts {
		if err := RecordConflict(ctx, q, kind, c, at); err != nil {
			return addon.SyncReport{}, err
		}
	}
	if err := applyGroups(ctx, tx, kind, p, userIDs, at, &rep); err != nil {
		return addon.SyncReport{}, err
	}
	if err := recordChanges(ctx, tx, at, Affected(p)); err != nil {
		return addon.SyncReport{}, err
	}
	return rep, nil
}

// previewCreates counts in rep, for a held sync, what applying p would
// create, and writes nothing: the accounts and groups created, the
// conflicts ("To link": the plan's, and each new account or group whose
// SID another row already carries, or an earlier one of the same sync, as
// CreateAccount and applyGroups find it by sidFor), and the administrators
// (the plan's, and the new accounts the directory makes administrators).
func previewCreates(ctx context.Context, tx *sql.Tx, p SyncPlan, rep *addon.SyncReport) error {
	taken := func(table, sid string, claimed map[string]bool) (bool, error) {
		_, holder, err := sidFor(ctx, tx, table, sid, 0)
		if err != nil {
			return false, err
		}
		if holder != 0 || (sid != "" && claimed[sid]) {
			return true, nil
		}
		if sid != "" {
			claimed[sid] = true
		}
		return false, nil
	}
	rep.Conflicts, rep.AdminsGranted = len(p.Conflicts), len(p.GrantAdmin)
	users := map[string]bool{}
	for _, u := range p.Create {
		t, err := taken("users", u.SID, users)
		if err != nil {
			return err
		}
		if t {
			rep.Conflicts++
			continue
		}
		rep.Created++
		if u.Admin {
			rep.AdminsGranted++
		}
	}
	groups := map[string]bool{}
	for _, g := range p.GroupCreate {
		t, err := taken("groups", g.SID, groups)
		if err != nil {
			return err
		}
		if t {
			rep.Conflicts++
			continue
		}
		rep.GroupsCreated++
	}
	return nil
}

// recentChanges is the count of accounts the syncs applied within
// BrakeWindow before at disabled or took out of a group (the brake's
// memory, directory_sync_changes).
func recentChanges(ctx context.Context, tx *sql.Tx, at int64) (int, error) {
	var n int
	err := tx.QueryRowContext(ctx, `SELECT coalesce(sum(accounts), 0) FROM directory_sync_changes WHERE at > ?`,
		at-int64(BrakeWindow/time.Second)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("read the brake's window: %w", err)
	}
	return n, nil
}

// recordChanges keeps n, the accounts one applied sync disabled or took out
// of a group, in the brake's window, and forgets what left it.
func recordChanges(ctx context.Context, tx *sql.Tx, at int64, n int) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM directory_sync_changes WHERE at <= ?`,
		at-int64(BrakeWindow/time.Second)); err != nil {
		return fmt.Errorf("trim the brake's window: %w", err)
	}
	if n == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO directory_sync_changes (at, accounts) VALUES (?, ?)`, at, n); err != nil {
		return fmt.Errorf("record the brake's window: %w", err)
	}
	return nil
}

func readGroups(ctx context.Context, tx *sql.Tx, kind string) ([]Group, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, name, source, coalesce(external_id, ''), directory_kind FROM groups ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("read the groups: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Group
	at := map[int64]int{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.Source, &g.ExternalID, &g.Kind); err != nil {
			return nil, fmt.Errorf("read the groups: %w", err)
		}
		at[g.ID] = len(out)
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the groups: %w", err)
	}
	mrows, err := tx.QueryContext(ctx, `SELECT m.group_id, m.user_id FROM group_members m
		JOIN groups g ON g.id = m.group_id WHERE g.source = 'ldap' AND g.directory_kind = ? ORDER BY m.group_id, m.user_id`, kind)
	if err != nil {
		return nil, fmt.Errorf("read the members: %w", err)
	}
	defer func() { _ = mrows.Close() }()
	for mrows.Next() {
		var gid, uid int64
		if err := mrows.Scan(&gid, &uid); err != nil {
			return nil, fmt.Errorf("read the members: %w", err)
		}
		if i, ok := at[gid]; ok {
			out[i].Members = append(out[i].Members, uid)
		}
	}
	return out, mrows.Err()
}

// applyGroups creates and updates the synced groups and replaces their
// members by the directory's. A group the directory no longer lists loses
// its members and is marked missing, never deleted: its rights and quota
// stay, with no effect while it is empty (owner's decision, 2026-11-26).
func applyGroups(ctx context.Context, tx *sql.Tx, kind string, p SyncPlan, users map[string]int64, at int64, rep *addon.SyncReport) error {
	members := func(gid int64, g addon.DirectoryGroup) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ?`, gid); err != nil {
			return fmt.Errorf("clear the members of group %d: %w", gid, err)
		}
		for _, ext := range g.Members {
			uid, ok := users[ext]
			if !ok {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO group_members (group_id, user_id) VALUES (?, ?)`, gid, uid); err != nil {
				return fmt.Errorf("add a member to group %d: %w", gid, err)
			}
		}
		return nil
	}
	for _, g := range p.GroupCreate {
		_, holder, err := sidFor(ctx, tx, "groups", g.SID, 0)
		if err != nil {
			return err
		}
		if holder != 0 {
			if err := store.New(tx).UpsertDirectoryConflict(ctx, store.UpsertDirectoryConflictParams{
				Kind: "group", Source: SourceLDAP, ExternalID: g.ExternalID, WantedName: g.Name,
				LocalID: sql.NullInt64{Int64: holder, Valid: true}, FoundAt: at, DirectoryKind: kind,
			}); err != nil {
				return fmt.Errorf("record the conflict of %s: %w", g.ExternalID, err)
			}
			rep.Conflicts++
			continue
		}
		var gid int64
		err = tx.QueryRowContext(ctx, `INSERT INTO groups (name, source, external_id, directory_sid, directory_seen_at, directory_kind)
			VALUES (?, 'ldap', ?, ?, ?, ?) RETURNING id`, g.Name, g.ExternalID, nullString(g.SID), at, kind).Scan(&gid)
		if err != nil {
			return fmt.Errorf("create the group of %s: %w", g.ExternalID, err)
		}
		if err := members(gid, g); err != nil {
			return err
		}
		rep.GroupsCreated++
	}
	for _, gu := range p.GroupUpdate {
		sid, _, err := sidFor(ctx, tx, "groups", gu.Group.SID, gu.ID)
		if err != nil {
			return err
		}
		// Counted only when the name, the members or the "missing" mark
		// really change: a sync with nothing new reports no update.
		var oldName string
		var wasMissing bool
		if err := tx.QueryRowContext(ctx, `SELECT name, directory_missing_since IS NOT NULL FROM groups
			WHERE id = ? AND source = 'ldap' AND directory_kind = ?`, gu.ID, kind).Scan(&oldName, &wasMissing); err != nil {
			return fmt.Errorf("read group %d: %w", gu.ID, err)
		}
		before, err := groupMemberIDs(ctx, tx, gu.ID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE groups SET name = ?, directory_sid = ?, directory_seen_at = ?,
			directory_missing_since = NULL WHERE id = ? AND source = 'ldap' AND directory_kind = ?`, gu.Name, sid, at, gu.ID, kind); err != nil {
			return fmt.Errorf("update group %d: %w", gu.ID, err)
		}
		if err := members(gu.ID, gu.Group); err != nil {
			return err
		}
		after, err := groupMemberIDs(ctx, tx, gu.ID)
		if err != nil {
			return err
		}
		if oldName != gu.Name || wasMissing || !slices.Equal(before, after) {
			rep.GroupsUpdated++
		}
	}
	for _, gid := range p.GroupMissing {
		if _, err := tx.ExecContext(ctx, `DELETE FROM group_members WHERE group_id = ?
			AND group_id IN (SELECT id FROM groups WHERE source = 'ldap' AND directory_kind = ?)`, gid, kind); err != nil {
			return fmt.Errorf("clear the members of missing group %d: %w", gid, err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE groups SET directory_missing_since = coalesce(directory_missing_since, ?)
			WHERE id = ? AND source = 'ldap' AND directory_kind = ?`, at, gid, kind); err != nil {
			return fmt.Errorf("mark group %d missing: %w", gid, err)
		}
	}
	return nil
}

// groupMemberIDs is the sorted ids of a group's members.
// setting is the core's setting key, "" when it is not set.
func setting(ctx context.Context, q *store.Queries, key string) (string, error) {
	v, err := q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the setting %s: %w", key, err)
	}
	return v, nil
}

// boolInt is b as an SQLite boolean column of type INTEGER.
func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func groupMemberIDs(ctx context.Context, tx *sql.Tx, gid int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM group_members WHERE group_id = ? ORDER BY user_id`, gid)
	if err != nil {
		return nil, fmt.Errorf("list the members of group %d: %w", gid, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read a member of group %d: %w", gid, err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SIDState is why a principal ResolveSIDs finds gets no imported rights:
// addon.Principal.Inactive.
func SIDState(disabled, missing bool) string {
	switch {
	case disabled:
		return "disabled"
	case missing:
		return "missing"
	}
	return ""
}

// ResolveSIDs maps sids to the accounts and groups that carry them; a
// disabled or missing one carries its SIDState.
func ResolveSIDs(ctx context.Context, q *store.Queries, sids []string) (map[string]addon.Principal, error) {
	out := map[string]addon.Principal{}
	if len(sids) == 0 {
		return out, nil
	}
	ns := make([]sql.NullString, len(sids))
	for i, s := range sids {
		ns[i] = sql.NullString{String: s, Valid: true}
	}
	us, err := q.ResolveUserSIDs(ctx, ns)
	if err != nil {
		return nil, fmt.Errorf("resolve the accounts' SIDs: %w", err)
	}
	for _, u := range us {
		out[u.DirectorySid.String] = addon.Principal{Kind: "user", ID: u.ID, Name: u.Username,
			Inactive: SIDState(u.Disabled, u.DirectoryMissingSince.Valid)}
	}
	gs, err := q.ResolveGroupSIDs(ctx, ns)
	if err != nil {
		return nil, fmt.Errorf("resolve the groups' SIDs: %w", err)
	}
	for _, g := range gs {
		out[g.DirectorySid.String] = addon.Principal{Kind: "group", ID: g.ID, Name: g.Name,
			Inactive: SIDState(false, g.DirectoryMissingSince.Valid)}
	}
	return out, nil
}
