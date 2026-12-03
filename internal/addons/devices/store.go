package devices

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// querier is a *sql.DB or a *sql.Tx.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type scanner interface{ Scan(dest ...any) error }

// inTx runs fn in one transaction. orrby.db takes the write lock when it
// begins (BEGIN IMMEDIATE), so a count and the insert it allows cannot be
// split by another request (security review of #252, 2026-11-23).
func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func fromMS(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

const deviceCols = `id, owner_id, name, created_at, last_seen_at`

func scanDevice(sc scanner) (Device, error) {
	var d Device
	var owner, created, seen int64
	if err := sc.Scan(&d.ID, &owner, &d.Name, &created, &seen); err != nil {
		return Device{}, err
	}
	d.Owner, d.CreatedAt, d.LastSeenAt = addon.UserID(owner), fromMS(created), fromMS(seen)
	return d, nil
}

// getDevice returns the device id, or the zero Device when there is none.
func getDevice(ctx context.Context, q querier, id string) (Device, error) {
	if id == "" {
		return Device{}, nil
	}
	d, err := scanDevice(q.QueryRowContext(ctx, `SELECT `+deviceCols+` FROM a_devices_devices WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Device{}, nil
	}
	return d, err
}

func listDevices(ctx context.Context, q querier, owner addon.UserID) ([]Device, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+deviceCols+` FROM a_devices_devices WHERE owner_id = ? ORDER BY created_at, id`, int64(owner))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func countDevices(ctx context.Context, q querier, owner addon.UserID) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_devices_devices WHERE owner_id = ?`, int64(owner)).Scan(&n)
	return n, err
}

func insertDevice(ctx context.Context, q querier, d Device) error {
	_, err := q.ExecContext(ctx, `INSERT INTO a_devices_devices (`+deviceCols+`) VALUES (?, ?, ?, ?, ?)`,
		d.ID, int64(d.Owner), d.Name, d.CreatedAt.UnixMilli(), d.LastSeenAt.UnixMilli())
	return err
}

func renameDevice(ctx context.Context, q querier, id, name string) error {
	_, err := q.ExecContext(ctx, `UPDATE a_devices_devices SET name = ? WHERE id = ?`, name, id)
	return err
}

func touchDevice(ctx context.Context, q querier, id string, at time.Time) error {
	_, err := q.ExecContext(ctx, `UPDATE a_devices_devices SET last_seen_at = ? WHERE id = ?`, at.UnixMilli(), id)
	return err
}

func deleteDevice(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM a_devices_devices WHERE id = ?`, id)
	return err
}

// sendRow is a send with what its JSON shows.
type sendRow struct {
	Send
	FromName, ToName string
	Saved            *savedJSON
}

const sendSelect = `SELECT s.id, s.owner_id, s.from_id, s.to_id, s.name, s.size, s.mime, s.state, s.created_at,
	f.name, t.name, s.saved_node_id, s.saved_name, s.saved_parent_id, s.saved_space_id
	FROM a_devices_sends s
	JOIN a_devices_devices f ON f.id = s.from_id
	JOIN a_devices_devices t ON t.id = s.to_id`

func scanSend(sc scanner) (sendRow, error) {
	var r sendRow
	var owner, created int64
	var state string
	var nodeID, name, parent sql.NullString
	var space sql.NullInt64
	if err := sc.Scan(&r.ID, &owner, &r.From, &r.To, &r.Name, &r.Size, &r.MIME, &state, &created,
		&r.FromName, &r.ToName, &nodeID, &name, &parent, &space); err != nil {
		return sendRow{}, err
	}
	r.Owner, r.State, r.CreatedAt = addon.UserID(owner), State(state), fromMS(created)
	if nodeID.Valid {
		r.Saved = &savedJSON{ID: nodeID.String, Name: name.String, SpaceID: space.Int64}
		if parent.Valid && parent.String != "" {
			p := parent.String
			r.Saved.ParentID = &p
		}
	}
	return r, nil
}

// getSend returns the send id, or the zero sendRow when there is none.
func getSend(ctx context.Context, q querier, id string) (sendRow, error) {
	r, err := scanSend(q.QueryRowContext(ctx, sendSelect+` WHERE s.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return sendRow{}, nil
	}
	return r, err
}

func listSends(ctx context.Context, q querier, where string, args ...any) ([]sendRow, error) {
	rows, err := q.QueryContext(ctx, sendSelect+` WHERE `+where+` ORDER BY s.created_at, s.id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []sendRow{}
	for rows.Next() {
		r, err := scanSend(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// incoming are the sends waiting for device whose bytes are all there:
// the target does not know a send that is still uploading.
func incoming(ctx context.Context, q querier, device string) ([]sendRow, error) {
	return listSends(ctx, q, `s.to_id = ? AND s.state IN ('pending', 'downloaded')`, device)
}

// outgoing are the sends of device still waiting.
func outgoing(ctx context.Context, q querier, device string) ([]sendRow, error) {
	return listSends(ctx, q, `s.from_id = ? AND s.state IN ('uploading', 'pending', 'downloaded')`, device)
}

// ofDevice are the sends from or to device still waiting.
func ofDevice(ctx context.Context, q querier, device string) ([]sendRow, error) {
	return listSends(ctx, q, `(s.from_id = ? OR s.to_id = ?) AND s.state IN ('uploading', 'pending', 'downloaded')`, device, device)
}

// due are the sends still waiting past their time at now.
func due(ctx context.Context, q querier, now time.Time) ([]sendRow, error) {
	return listSends(ctx, q, `s.state IN ('uploading', 'pending', 'downloaded') AND s.expires_at <= ?`, now.UnixMilli())
}

func countWaiting(ctx context.Context, q querier, owner addon.UserID) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM a_devices_sends WHERE owner_id = ? AND state IN ('uploading', 'pending', 'downloaded')`,
		int64(owner)).Scan(&n)
	return n, err
}

func insertSend(ctx context.Context, q querier, s Send, now time.Time) error {
	_, err := q.ExecContext(ctx, `INSERT INTO a_devices_sends
		(id, owner_id, from_id, to_id, name, size, mime, state, created_at, expires_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, int64(s.Owner), s.From, s.To, s.Name, s.Size, s.MIME, string(s.State),
		s.CreatedAt.UnixMilli(), ExpiresAt(s).UnixMilli(), now.UnixMilli())
	return err
}

// setState moves the send id from the state from to the state to, and
// reports whether it was still in from.
func setState(ctx context.Context, q querier, id string, from, to State, now time.Time, saved *addon.Node) (bool, error) {
	var res sql.Result
	var err error
	if saved != nil {
		var parent any
		if saved.ParentID != "" {
			parent = saved.ParentID
		}
		res, err = q.ExecContext(ctx, `UPDATE a_devices_sends SET state = ?, updated_at = ?,
			saved_node_id = ?, saved_name = ?, saved_parent_id = ?, saved_space_id = ?
			WHERE id = ? AND state = ?`, string(to), now.UnixMilli(), saved.ID, saved.Name, parent, saved.SpaceID, id, string(from))
	} else {
		res, err = q.ExecContext(ctx, `UPDATE a_devices_sends SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
			string(to), now.UnixMilli(), id, string(from))
	}
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func deleteSend(ctx context.Context, q querier, id string) error {
	_, err := q.ExecContext(ctx, `DELETE FROM a_devices_sends WHERE id = ?`, id)
	return err
}

// overBefore are the ids of the sends that are over and whose time ended
// before before: the sends purgeOver forgets.
func overBefore(ctx context.Context, q querier, before time.Time) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM a_devices_sends
		WHERE state NOT IN ('uploading', 'pending', 'downloaded') AND expires_at < ? ORDER BY id`, before.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// purgeOver deletes the sends that are over and whose time ended before
// before: a late action on them then answers 404 instead of 410.
func purgeOver(ctx context.Context, q querier, before time.Time) error {
	_, err := q.ExecContext(ctx, `DELETE FROM a_devices_sends
		WHERE state NOT IN ('uploading', 'pending', 'downloaded') AND expires_at < ?`, before.UnixMilli())
	return err
}
