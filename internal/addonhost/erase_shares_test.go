//go:build addontest

package addonhost

import (
	"net/http"
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/addons/calendar"
	"github.com/quelquun667/orrby/internal/addons/reminders"
)

// "Erase the data" of a component (eraseLocked) deletes what it shared, and
// nothing of another component; "Keep the data" keeps it.
func TestEraseShares(t *testing.T) {
	e := newAdminEnv(t, calendar.New(), reminders.New())
	e.want(e.apply(e.admin, `{"changes":[{"id":"calendar","action":"add"},{"id":"reminders","action":"add"}]}`), http.StatusOK)
	e.exec(`INSERT INTO users (id, username, password_hash) VALUES (50, 'kim', 'x')`)
	e.exec(`INSERT INTO groups (id, name) VALUES (60, 'Club')`)
	e.exec(`INSERT INTO addon_shares (addon_id, object_id, owner_id, principal_type, principal_id, level, created_at) VALUES
		('calendar', '11', 1, 'user', 50, 'read', 1), ('calendar', '12', 1, 'group', 60, 'edit', 1),
		('reminders', '21', 1, 'user', 50, 'edit', 1), ('calendarx', '11', 1, 'user', 50, 'read', 1)`)
	rows := func() []string {
		t.Helper()
		r, err := e.db.QueryContext(t.Context(), `SELECT addon_id || ' ' || object_id || ' ' || principal_type FROM addon_shares`)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		var got []string
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				t.Fatal(err)
			}
			got = append(got, s)
		}
		slices.Sort(got)
		return got
	}
	all := []string{"calendar 11 user", "calendar 12 group", "calendarx 11 user", "reminders 21 user"}
	e.want(e.apply(e.admin, `{"changes":[{"id":"calendar","action":"remove","data":"keep"}]}`), http.StatusOK)
	if got := rows(); !slices.Equal(got, all) {
		t.Fatalf("after a removal that keeps the data: %v, want %v", got, all)
	}
	e.want(e.apply(e.admin, e.erases(e.erase("calendar", "removed"))), http.StatusOK)
	if got, want := rows(), []string{"calendarx 11 user", "reminders 21 user"}; !slices.Equal(got, want) {
		t.Fatalf("after the erase of calendar: %v, want %v", got, want)
	}
}
