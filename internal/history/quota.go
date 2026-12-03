package history

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

// effectiveQuotas puts in each row the effective quota of its space
// (quota.LimitOf: a person's own, their groups' or the server's default, a
// team space's own) in place of the owner's own quota that HistoryUsage
// reads: the old versions of a space limited by a group or of a team space
// have their cap too (#274). The mode ("warn") does not lift the cap.
func effectiveQuotas(ctx context.Context, q *store.Queries, rows []store.HistoryUsageRow) ([]store.HistoryUsageRow, error) {
	if len(rows) == 0 {
		return rows, nil
	}
	d, err := quota.LoadDefaults(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		sp, err := q.GetSpace(ctx, rows[i].SpaceID)
		if err != nil {
			return nil, fmt.Errorf("history: space %d: %w", rows[i].SpaceID, err)
		}
		limit, err := quota.LimitOf(ctx, q, sp, d)
		if err != nil {
			return nil, fmt.Errorf("history: quota of space %d: %w", sp.ID, err)
		}
		rows[i].QuotaBytes = sql.NullInt64{}
		if limit != nil {
			rows[i].QuotaBytes = sql.NullInt64{Int64: *limit, Valid: true}
		}
	}
	return rows, nil
}
