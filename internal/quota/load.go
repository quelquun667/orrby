package quota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"

	"github.com/quelquun667/orrby/internal/db/store"
)

// The settings keys of the server's defaults (00032; a key not there reads
// as its default).
const (
	KeyDefaultBytes = "quota_default_bytes"
	KeyAlertPercent = "quota_alert_percent"
	KeyFullMode     = "quota_full_mode"
)

// Subject is whose quota a file counts in: a person (UserID), a team space
// (SpaceID), or nobody (both 0: a mounted space).
type Subject struct {
	UserID  int64
	SpaceID int64
}

// None reports whether the subject counts in no quota.
func (s Subject) None() bool { return s.UserID == 0 && s.SpaceID == 0 }

// Key is the subject as one number (the uploads' index and metadata): the
// person's id, minus the team space's id, or 0.
func (s Subject) Key() int64 {
	if s.UserID != 0 {
		return s.UserID
	}
	return -s.SpaceID
}

// SubjectOfKey is the subject of a Key.
func SubjectOfKey(k int64) Subject {
	if k < 0 {
		return Subject{SpaceID: -k}
	}
	return Subject{UserID: k}
}

// SubjectFor is whose quota a file of sp counts in: a personal space its
// owner's, a team space its own, a mounted space nobody's.
func SubjectFor(sp store.Space) Subject {
	switch {
	case sp.Type == "mounted":
		return Subject{}
	case sp.OwnerID.Valid:
		return Subject{UserID: sp.OwnerID.Int64}
	default:
		return Subject{SpaceID: sp.ID}
	}
}

// Status is a quota and the bytes it counts now.
type Status struct {
	Effective
	Used int64
}

// LoadDefaults reads the server's defaults.
func LoadDefaults(ctx context.Context, q *store.Queries) (Defaults, error) {
	d := Defaults{AlertPercent: DefaultAlertPercent, Mode: DefaultMode}
	v, ok, err := setting(ctx, q, KeyDefaultBytes)
	if err != nil {
		return d, err
	}
	if n, perr := strconv.ParseInt(v, 10, 64); ok && perr == nil && n >= 0 {
		d.DefaultBytes = &n
	}
	if v, ok, err = setting(ctx, q, KeyAlertPercent); err != nil {
		return d, err
	}
	if n, perr := strconv.ParseInt(v, 10, 64); ok && perr == nil && n >= 1 && n <= 100 {
		d.AlertPercent = n
	}
	if v, ok, err = setting(ctx, q, KeyFullMode); err != nil {
		return d, err
	}
	if ok && ValidMode(v) {
		d.Mode = Mode(v)
	}
	return d, nil
}

func setting(ctx context.Context, q *store.Queries, key string) (string, bool, error) {
	v, err := q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("quota: read setting %s: %w", key, err)
	}
	return v, true, nil
}

// UserSettings are a person's own settings as stored.
func UserSettings(u store.User) Settings {
	return settingsOf(u.QuotaBytes, u.QuotaUnlimited, u.QuotaAlertPercent, u.QuotaFullMode)
}

// GroupOf is a group's settings as stored.
func GroupOf(g store.Group) GroupSettings {
	return GroupSettings{ID: g.ID, Settings: settingsOf(g.QuotaBytes, g.QuotaUnlimited, g.QuotaAlertPercent, g.QuotaFullMode)}
}

// SpaceSettings are a team space's own settings as stored.
func SpaceSettings(sp store.Space) Settings {
	return settingsOf(sp.QuotaBytes, false, sp.QuotaAlertPercent, sp.QuotaFullMode)
}

func settingsOf(b sql.NullInt64, unlimited bool, alert sql.NullInt64, mode sql.NullString) Settings {
	s := Settings{Unlimited: unlimited, Mode: Mode(mode.String)}
	if b.Valid {
		v := b.Int64
		s.Bytes = &v
	}
	if alert.Valid {
		v := alert.Int64
		s.AlertPercent = &v
	}
	return s
}

// ForUser is the effective quota of u (ForPerson with their groups and the
// server's defaults).
func ForUser(ctx context.Context, q *store.Queries, u store.User) (Effective, error) {
	d, err := LoadDefaults(ctx, q)
	if err != nil {
		return Effective{}, err
	}
	return forUser(ctx, q, u, d)
}

func forUser(ctx context.Context, q *store.Queries, u store.User, d Defaults) (Effective, error) {
	rows, err := q.ListGroupsOfUser(ctx, u.ID)
	if err != nil {
		return Effective{}, fmt.Errorf("quota: groups of user %d: %w", u.ID, err)
	}
	groups := make([]GroupSettings, 0, len(rows))
	for _, g := range rows {
		groups = append(groups, GroupOf(g))
	}
	return ForPerson(UserSettings(u), groups, d), nil
}

// Load reads the quota of s and the bytes it counts now: a person's files
// of their personal spaces (trash included) and their components' objects
// (UsedBytes), a team space's files (SpaceUsedBytes). A subject with no
// quota (mounted) has no limit and 0 bytes.
func Load(ctx context.Context, q *store.Queries, s Subject) (Status, error) {
	if s.None() {
		return Status{Effective: Effective{Source: SourceNone, AlertPercent: DefaultAlertPercent, Mode: DefaultMode}}, nil
	}
	d, err := LoadDefaults(ctx, q)
	if err != nil {
		return Status{}, err
	}
	if s.UserID != 0 {
		u, err := q.GetUserByID(ctx, s.UserID)
		if err != nil {
			return Status{}, fmt.Errorf("quota: user %d: %w", s.UserID, err)
		}
		e, err := forUser(ctx, q, u, d)
		if err != nil {
			return Status{}, err
		}
		used, err := q.UsedBytes(ctx, sql.NullInt64{Int64: u.ID, Valid: true})
		if err != nil {
			return Status{}, fmt.Errorf("quota: used bytes of user %d: %w", u.ID, err)
		}
		return Status{Effective: e, Used: used}, nil
	}
	sp, err := q.GetSpace(ctx, s.SpaceID)
	if err != nil {
		return Status{}, fmt.Errorf("quota: space %d: %w", s.SpaceID, err)
	}
	used, err := q.SpaceUsedBytes(ctx, sp.ID)
	if err != nil {
		return Status{}, fmt.Errorf("quota: used bytes of space %d: %w", sp.ID, err)
	}
	return Status{Effective: ForSpace(SpaceSettings(sp), d), Used: used}, nil
}

// LimitOf is the effective quota of the files of sp (SubjectFor: its
// owner's, inherited from a group or the server's default included, or the
// team space's own), without the bytes it counts; nil when there is none.
// d is LoadDefaults' (read once for many spaces).
func LimitOf(ctx context.Context, q *store.Queries, sp store.Space, d Defaults) (*int64, error) {
	switch s := SubjectFor(sp); {
	case s.UserID != 0:
		u, err := q.GetUserByID(ctx, s.UserID)
		if err != nil {
			return nil, fmt.Errorf("quota: user %d: %w", s.UserID, err)
		}
		e, err := forUser(ctx, q, u, d)
		if err != nil {
			return nil, err
		}
		return e.Limit, nil
	case s.SpaceID != 0:
		return ForSpace(SpaceSettings(sp), d).Limit, nil
	}
	return nil, nil
}

// LoadRules reads every file type rule.
func LoadRules(ctx context.Context, q *store.Queries) ([]Rule, error) {
	rows, err := q.ListFileTypeRules(ctx)
	if err != nil {
		return nil, fmt.Errorf("quota: file type rules: %w", err)
	}
	rules := make([]Rule, 0, len(rows))
	for _, r := range rows {
		rules = append(rules, Rule{ID: r.ID, Scope: r.Scope, GroupID: r.GroupID.Int64, SpaceID: r.SpaceID.Int64,
			Kind: r.Kind, Pattern: r.Pattern, Effect: r.Effect})
	}
	return rules, nil
}

// PlaceOf is sp as the file type rules see it: a team space, a personal
// space with its owner's groups, or a mounted space (the server's rules).
func PlaceOf(ctx context.Context, q *store.Queries, sp store.Space) (Place, error) {
	switch s := SubjectFor(sp); {
	case s.SpaceID != 0:
		return Place{SpaceID: sp.ID, Team: true}, nil
	case s.UserID != 0:
		ids, err := q.ListUserGroupIDs(ctx, s.UserID)
		if err != nil {
			return Place{}, fmt.Errorf("quota: groups of user %d: %w", s.UserID, err)
		}
		return Place{SpaceID: sp.ID, GroupIDs: ids}, nil
	}
	return Place{SpaceID: sp.ID}, nil
}

// CheckName returns the rule that refuses a file named name in sp, or nil
// when it is allowed.
func CheckName(ctx context.Context, q *store.Queries, sp store.Space, name string) (*Rule, error) {
	rules, err := LoadRules(ctx, q)
	if err != nil || len(rules) == 0 {
		return nil, err
	}
	place, err := PlaceOf(ctx, q, sp)
	if err != nil {
		return nil, err
	}
	if ok, r := FileTypeAllowed(rules, name, MimeFromName(name), place); !ok {
		return r, nil
	}
	return nil, nil
}
