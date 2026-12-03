package api

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

// The quota of a person on the Users page (#274). This file belongs to
// #274 alone: updateUser and the user's JSON call these hooks, wired once
// by #271, so that #272, #274 and #275 never edit the same lines.

// quotaSettingsJSON is QuotaSettings (types.ts).
type quotaSettingsJSON struct {
	Bytes        *int64  `json:"bytes"`
	Unlimited    bool    `json:"unlimited"`
	AlertPercent *int64  `json:"alertPercent"`
	FullMode     *string `json:"fullMode"`
}

func toQuotaSettingsJSON(s quota.Settings) quotaSettingsJSON {
	j := quotaSettingsJSON{Bytes: s.Bytes, Unlimited: s.Unlimited, AlertPercent: s.AlertPercent}
	if s.Mode != "" {
		m := string(s.Mode)
		j.FullMode = &m
	}
	return j
}

// effectiveQuotaJSON is EffectiveQuota (types.ts).
type effectiveQuotaJSON struct {
	LimitBytes   *int64 `json:"limitBytes"`
	Source       string `json:"source"`
	GroupID      *int64 `json:"groupId,omitempty"`
	AlertPercent int64  `json:"alertPercent"`
	FullMode     string `json:"fullMode"`
	UsedBytes    int64  `json:"usedBytes"`
	State        string `json:"state"`
}

func toEffectiveQuotaJSON(e quota.Effective, used int64) *effectiveQuotaJSON {
	j := &effectiveQuotaJSON{LimitBytes: e.Limit, Source: string(e.Source), AlertPercent: e.AlertPercent,
		FullMode: string(e.Mode), UsedBytes: used, State: string(e.State(used))}
	if e.Source == quota.SourceGroup {
		id := e.GroupID
		j.GroupID = &id
	}
	return j
}

// hasQuota reports whether some limit applies to u (the effective quota):
// such an account sees its quota, not the server's disk (homeDiskShown).
func hasQuota(ctx context.Context, q *store.Queries, u store.User) (bool, error) {
	e, err := quota.ForUser(ctx, q, u)
	return e.Limit != nil, err
}

// applyUserQuota saves the `quota` of PATCH /admin/users/{id}, in the
// transaction of the change (raw is null when the field is absent: the
// quota is kept). 422 with `quota.<field>` for a value outside the rules.
func applyUserQuota(ctx context.Context, q *store.Queries, target store.User, raw json.RawMessage) error {
	if !fieldSent(raw) {
		return nil
	}
	s, bad := quota.ParseSettings(raw, false)
	if bad != nil {
		return quotaFieldsError(bad)
	}
	p := store.SetUserQuotaParams{QuotaUnlimited: s.Unlimited, ID: target.ID}
	p.QuotaBytes, p.QuotaAlertPercent, p.QuotaFullMode = quotaColumns(s)
	if _, err := q.SetUserQuota(ctx, p); err != nil {
		return fmt.Errorf("set quota of user %d: %w", target.ID, err)
	}
	return nil
}

// fillUserQuota sets `quota` (administration only) and `effectiveQuota`
// (administration, and GET /auth/me for the caller's own) in the person's
// JSON. The used bytes are the ones the JSON already carries (UsedBytes).
func fillUserQuota(ctx context.Context, q *store.Queries, u store.User, j *userJSON, admin bool) error {
	e, err := quota.ForUser(ctx, q, u)
	if err != nil {
		return err
	}
	if admin {
		j.Quota = toQuotaSettingsJSON(quota.UserSettings(u))
	}
	j.EffectiveQuota = toEffectiveQuotaJSON(e, j.UsedBytes)
	return nil
}
