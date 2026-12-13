package reminders

import (
	"context"
	"database/sql"

	"github.com/quelquun667/orrby/internal/addon"
)

// view is what one person chose for one list they see (S7, 1.9.0): hidden
// or shown, their own colour and their own order, set in the web or by a
// device. A list without a row is shown, in its own colour and order.
type view struct {
	hidden bool
	// colour is a name of Colours set in the web, "" for the list's own.
	colour string
	// davColour is a colour a device set (#RRGGBBAA), "" for none.
	davColour string
	ordering  sql.NullInt64
}

// views reads person's choices, by list id.
func views(ctx context.Context, q querier, person addon.UserID) (map[int64]view, error) {
	rows, err := q.QueryContext(ctx, `SELECT list_id, hidden, colour, dav_colour, ordering FROM a_reminders_views
		WHERE user_id = ?`, int64(person))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]view{}
	for rows.Next() {
		var id int64
		var v view
		if err := rows.Scan(&id, &v.hidden, &v.colour, &v.davColour, &v.ordering); err != nil {
			return nil, err
		}
		out[id] = v
	}
	return out, rows.Err()
}

// viewOf reads person's choices for one list; the zero view when none.
func viewOf(ctx context.Context, q querier, person addon.UserID, listID int64) (view, error) {
	var v view
	err := q.QueryRowContext(ctx, `SELECT hidden, colour, dav_colour, ordering FROM a_reminders_views
		WHERE user_id = ? AND list_id = ?`, int64(person), listID).Scan(&v.hidden, &v.colour, &v.davColour, &v.ordering)
	if err == sql.ErrNoRows {
		return view{}, nil
	}
	return v, err
}

// putView keeps person's choices for one list (an upsert, never a REPLACE:
// a REPLACE would delete the row first).
func putView(ctx context.Context, q querier, person addon.UserID, listID int64, v view) error {
	_, err := q.ExecContext(ctx, `INSERT INTO a_reminders_views (user_id, list_id, hidden, colour, dav_colour, ordering)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, list_id) DO UPDATE SET hidden = excluded.hidden, colour = excluded.colour,
			dav_colour = excluded.dav_colour, ordering = excluded.ordering`,
		int64(person), listID, v.hidden, v.colour, v.davColour, v.ordering)
	return err
}
