package directory

import (
	"context"
	"database/sql"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// Tests of the security review of #311 (owner's decisions, 2026-11-26).

func someUsers(n int) []addon.DirectoryUser {
	var us []addon.DirectoryUser
	for i := range n {
		us = append(us, addon.DirectoryUser{ExternalID: "e" + strconv.Itoa(i), Username: "user" + strconv.Itoa(i)})
	}
	return us
}

func countRows(t *testing.T, conn *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRowContext(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// "Finance" taken out of the directory: its members lose the access its
// folders gave them, and the group stays, marked missing, with its rights.
func TestGoneGroupLosesItsMembersAndTheirAccess(t *testing.T) {
	conn := openDB(t)
	ctx := t.Context()
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(20)
	finance := addon.DirectoryGroup{ExternalID: "gg", Name: "Finance", Members: []string{"e0"}}
	applyTx(t, conn, addon.Snapshot{Users: us, Groups: []addon.DirectoryGroup{finance}}, now)
	if _, err := conn.ExecContext(ctx, `INSERT INTO spaces (name, type) VALUES ('Finance', 'managed')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO acl_entries (space_id, principal_type, principal_id, level)
		SELECT s.id, 'group', g.id, 'full' FROM spaces s, groups g WHERE s.name = 'Finance' AND g.name = 'Finance'`); err != nil {
		t.Fatal(err)
	}
	q := store.New(conn)
	u0, err := q.GetUserByUsername(ctx, "user0")
	if err != nil {
		t.Fatal(err)
	}
	if full, err := q.HasFullEntry(ctx, u0.ID); err != nil || !full {
		t.Fatalf("before: user0's access through Finance = %v, %v", full, err)
	}
	rep := applyTx(t, conn, addon.Snapshot{Users: us}, now.Add(time.Hour))
	if rep.Held || rep.MembersRemoved != 1 {
		t.Fatalf("Finance gone: %+v", rep)
	}
	if full, err := q.HasFullEntry(ctx, u0.ID); err != nil || full {
		t.Errorf("after: user0 keeps the access of the gone Finance (%v, %v)", full, err)
	}
	if n := countRows(t, conn, `SELECT count(*) FROM groups WHERE name = 'Finance' AND directory_missing_since IS NOT NULL`); n != 1 {
		t.Error("Finance is not kept, marked missing")
	}
	if n := countRows(t, conn, `SELECT count(*) FROM acl_entries WHERE principal_type = 'group'`); n != 1 {
		t.Error("Finance's rights were not kept")
	}
}

// Taking members out of a gone group counts in the brake.
func TestGoneGroupCountsInTheBrake(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(20)
	all := addon.DirectoryGroup{ExternalID: "gg", Name: "Staff", Members: []string{"e0", "e1", "e2", "e3"}}
	applyTx(t, conn, addon.Snapshot{Users: us, Groups: []addon.DirectoryGroup{all}}, now)
	rep := applyTx(t, conn, addon.Snapshot{Users: us}, now.Add(time.Hour))
	if !rep.Held || rep.MembersRemoved != 4 || rep.HeldFor[0] != addon.HoldDisable {
		t.Fatalf("4 of 20 out of a gone group: %+v", rep)
	}
	if n := countRows(t, conn, `SELECT count(*) FROM group_members`); n != 4 {
		t.Errorf("a held sync removed members: %d left", n)
	}
}

// The brake keeps 24 hours: 4 accounts per sync out of 50 are held at the
// second sync, and free again a day later.
func TestBrakeBySmallStepsIsHeld(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(50)
	applyTx(t, conn, addon.Snapshot{Users: us}, now)
	if rep := applyTx(t, conn, addon.Snapshot{Users: us[:46]}, now.Add(time.Hour)); rep.Held {
		t.Fatalf("4 of 50: %+v", rep)
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: us[:42]}, now.Add(2*time.Hour)); !rep.Held {
		t.Fatalf("8 of 50 within a day: %+v", rep)
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: us[:42]}, now.Add(26*time.Hour)); rep.Held || rep.Disabled != 4 {
		t.Fatalf("4 more a day later: %+v", rep)
	}
}

// One invalid entry holds the whole sync, even in a small directory.
func TestBrakeOneInvalidEntryHolds(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(4)
	applyTx(t, conn, addon.Snapshot{Users: us}, now)
	rep := applyTx(t, conn, addon.Snapshot{Users: []addon.DirectoryUser{{ExternalID: "", Username: "x"}}}, now.Add(time.Hour))
	if !rep.Held || rep.Rejected != 1 {
		t.Fatalf("one invalid entry: %+v", rep)
	}
	// A name that cannot even be listed "To link" (a control character);
	// one Orrby only refuses ("bad name!") is listed and no longer holds
	// (#329, invalid_name_test.go).
	rep = applyTx(t, conn, addon.Snapshot{Users: append(us, addon.DirectoryUser{ExternalID: "e9", Username: "bad\x01name"})},
		now.Add(2*time.Hour))
	if !rep.Held || len(rep.HeldFor) != 1 || rep.HeldFor[0] != addon.HoldInvalid {
		t.Fatalf("4 good, 1 invalid: %+v", rep)
	}
	if n := countRows(t, conn, `SELECT count(*) FROM users WHERE disabled = 1`); n != 0 {
		t.Errorf("%d accounts disabled by a held sync", n)
	}
}

// The role follows the directory only with its administrators group set;
// each change is journaled; more than one new administrator holds.
func TestDirectoryAdminRole(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(10)
	applyTx(t, conn, addon.Snapshot{Users: us}, now)
	admins := func() int { return countRows(t, conn, `SELECT count(*) FROM users WHERE is_admin = 1`) }
	lines := func(action string) int {
		return countRows(t, conn, `SELECT count(*) FROM audit_log WHERE action = ?`, action)
	}
	us[0].Admin = true
	// Without the group set, Admin is never read.
	if rep := applyTx(t, conn, addon.Snapshot{Users: us}, now.Add(time.Hour)); rep.AdminsGranted != 0 || admins() != 0 {
		t.Fatalf("no admins group: %+v, %d admins", rep, admins())
	}
	// With it: one is granted, journaled.
	if rep := applyTx(t, conn, addon.Snapshot{Users: us, AdminGroupSet: true}, now.Add(2*time.Hour)); rep.Held ||
		rep.AdminsGranted != 1 || admins() != 1 || lines("directory.admin_granted") != 1 {
		t.Fatalf("one admin: %+v, %d admins", rep, admins())
	}
	// Taken back: journaled.
	us[0].Admin = false
	if rep := applyTx(t, conn, addon.Snapshot{Users: us, AdminGroupSet: true}, now.Add(3*time.Hour)); rep.AdminsRevoked != 1 ||
		admins() != 0 || lines("directory.admin_revoked") != 1 {
		t.Fatalf("revoked: %+v, %d admins", rep, admins())
	}
	// Without the group set again, an Orrby administrator's choice stays.
	if _, err := conn.ExecContext(t.Context(), `UPDATE users SET is_admin = 1 WHERE username = 'user5'`); err != nil {
		t.Fatal(err)
	}
	if applyTx(t, conn, addon.Snapshot{Users: us}, now.Add(4*time.Hour)); admins() != 1 {
		t.Fatal("a sync without the admins group took a role")
	}
	// Two at once (one found again, one new): held, nothing written.
	us[1].Admin = true
	more := append(us, addon.DirectoryUser{ExternalID: "e99", Username: "newboss", Admin: true})
	rep := applyTx(t, conn, addon.Snapshot{Users: more, AdminGroupSet: true}, now.Add(5*time.Hour))
	if !rep.Held || rep.HeldFor[len(rep.HeldFor)-1] != addon.HoldAdmins || rep.AdminsGranted != 2 {
		t.Fatalf("two new admins: %+v", rep)
	}
	if n := countRows(t, conn, `SELECT count(*) FROM users WHERE username IN ('user1', 'newboss') AND is_admin = 1`); n != 0 {
		t.Errorf("a held sync made %d administrators", n)
	}
}
