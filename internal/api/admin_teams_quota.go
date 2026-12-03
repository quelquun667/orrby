package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

// The quota of a group and of a team space, as the pages of #272 send it
// (`quota` of POST and PATCH /admin/groups and /admin/spaces), with the
// rules of #274 (quota.ParseSettings), as applyUserQuota for a person. Both
// run in the transaction of the change: a refused quota leaves nothing
// written.

// applyGroupQuota saves the quota settings of group id (raw null: not sent,
// the quota is kept). A group's quota is the default of each of its members
// (quota.ForPerson), so it may be unlimited. 422 with `quota.<field>` for a
// value outside the rules.
func applyGroupQuota(ctx context.Context, q *store.Queries, id int64, raw json.RawMessage) error {
	if !fieldSent(raw) {
		return nil
	}
	s, bad := quota.ParseSettings(raw, false)
	if bad != nil {
		return quotaFieldsError(bad)
	}
	p := store.SetGroupQuotaParams{QuotaUnlimited: s.Unlimited, ID: id}
	p.QuotaBytes, p.QuotaAlertPercent, p.QuotaFullMode = quotaColumns(s)
	if _, err := q.SetGroupQuota(ctx, p); err != nil {
		return fmt.Errorf("set quota of group %d: %w", id, err)
	}
	return nil
}

// applySpaceQuota saves the quota settings of team space id (raw null: not
// sent, the quota is kept). A team space has no `unlimited` (no bytes is
// no limit), so ParseSettings refuses it there.
func applySpaceQuota(ctx context.Context, q *store.Queries, id int64, raw json.RawMessage) error {
	if !fieldSent(raw) {
		return nil
	}
	s, bad := quota.ParseSettings(raw, true)
	if bad != nil {
		return quotaFieldsError(bad)
	}
	p := store.SetSpaceQuotaParams{ID: id}
	p.QuotaBytes, p.QuotaAlertPercent, p.QuotaFullMode = quotaColumns(s)
	if _, err := q.SetSpaceQuota(ctx, p); err != nil {
		return fmt.Errorf("set quota of space %d: %w", id, err)
	}
	return nil
}

// quotaFieldsError is the 422 of a refused QuotaSettings: `quota` for the
// whole object, `quota.<field>` for one field.
func quotaFieldsError(bad map[string]string) error {
	fields := map[string]string{}
	for k, v := range bad {
		if k == "" {
			fields["quota"] = v
		} else {
			fields["quota."+k] = v
		}
	}
	return &apiError{message: "Some fields are invalid.", fields: fields}
}

// quotaColumns are the nullable columns of settings s.
func quotaColumns(s quota.Settings) (bytes, alert sql.NullInt64, mode sql.NullString) {
	if s.Bytes != nil {
		bytes = sql.NullInt64{Int64: *s.Bytes, Valid: true}
	}
	if s.AlertPercent != nil {
		alert = sql.NullInt64{Int64: *s.AlertPercent, Valid: true}
	}
	if s.Mode != "" {
		mode = sql.NullString{String: string(s.Mode), Valid: true}
	}
	return bytes, alert, mode
}
