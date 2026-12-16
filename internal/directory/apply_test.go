package directory

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Open(filepath.Join(dir, "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := db.Migrate(context.Background(), conn, dir, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	return conn
}

func applyTx(t *testing.T, conn *sql.DB, snap addon.Snapshot, now time.Time) addon.SyncReport {
	t.Helper()
	return applyAt(t, conn, snap, now, false)
}

// applyForced is an administrator's "Apply anyway".
func applyForced(t *testing.T, conn *sql.DB, snap addon.Snapshot, now time.Time) addon.SyncReport {
	t.Helper()
	return applyAt(t, conn, snap, now, true)
}

func applyAt(t *testing.T, conn *sql.DB, snap addon.Snapshot, now time.Time, force bool) addon.SyncReport {
	t.Helper()
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	gate := inflight.New()
	defer gate.Track(tx)()
	rep, err := Apply(context.Background(), gate, tx, KindLDAP, snap, now, force)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestApply(t *testing.T) {
	ctx := context.Background()
	conn := openDB(t)
	q := store.New(conn)
	if _, err := q.CreateUser(ctx, store.CreateUserParams{Username: "alex", IsAdmin: true, Source: "local",
		PasswordHash: sql.NullString{String: "x", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	users := []addon.DirectoryUser{{ExternalID: "g-alex", Username: "Alex"}}
	for _, n := range []string{"lou", "sam", "kim", "max", "noa", "eli"} {
		users = append(users, addon.DirectoryUser{ExternalID: "g-" + n, Username: n, Email: n + "@example.test"})
	}
	snap := addon.Snapshot{Users: users, Groups: []addon.DirectoryGroup{{ExternalID: "gg-1", Name: "IT", Members: []string{"g-lou", "g-sam", "g-alex"}}}}
	rep := applyTx(t, conn, snap, now)
	if rep.Created != 6 || rep.Conflicts != 1 || rep.GroupsCreated != 1 || rep.Held {
		t.Fatalf("first sync: %+v", rep)
	}
	alex, err := q.GetUserByUsername(ctx, "alex")
	if err != nil || alex.Source != "local" || !alex.PasswordHash.Valid {
		t.Fatalf("the local alex was touched: %+v, %v", alex, err)
	}
	var members int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM group_members m JOIN groups g ON g.id = m.group_id WHERE g.name = 'IT'`).Scan(&members); err != nil || members != 2 {
		t.Errorf("IT has %d members (%v), want 2 (alex is a conflict, never merged)", members, err)
	}

	// Five of six gone at once: held, nothing written.
	rep = applyTx(t, conn, addon.Snapshot{Users: users[:2]}, now.Add(time.Hour))
	if !rep.Held || rep.WouldDisable != 5 {
		t.Fatalf("held sync: %+v", rep)
	}
	sam, _ := q.GetUserByUsername(ctx, "sam")
	if sam.Disabled {
		t.Fatal("a held sync disabled sam")
	}

	// One disabled in the directory: disabled by the directory, kept. The
	// groups the snapshot no longer lists lose their members too: over the
	// brake, applied anyway (owner's decisions, 2026-11-26).
	users[2].Disabled = true
	rep = applyForced(t, conn, addon.Snapshot{Users: users}, now.Add(2*time.Hour))
	if rep.Disabled != 1 {
		t.Fatalf("disable: %+v", rep)
	}
	sam, _ = q.GetUserByUsername(ctx, "sam")
	if !sam.Disabled || sam.DisabledBy.String != ByDirectory {
		t.Fatalf("sam: %+v", sam)
	}
	// Enabled again in the directory: enabled again.
	users[2].Disabled = false
	if rep = applyTx(t, conn, addon.Snapshot{Users: users}, now.Add(3*time.Hour)); rep.Reenabled != 1 {
		t.Fatalf("reenable: %+v", rep)
	}
	// Disabled by an administrator: the directory never enables it.
	tx, _ := conn.BeginTx(ctx, nil)
	gate := inflight.New()
	end := gate.Track(tx)
	if err := DisableAccount(ctx, gate, tx, sam.ID, ByAdmin, now); err != nil {
		t.Fatal(err)
	}
	_ = tx.Commit()
	end()
	if rep = applyTx(t, conn, addon.Snapshot{Users: users}, now.Add(4*time.Hour)); rep.Reenabled != 0 {
		t.Fatalf("an admin's choice undone: %+v", rep)
	}
	// Gone from the directory: disabled, listed missing, never deleted.
	// With sam's within 24 hours, over the brake: applied anyway.
	if rep = applyForced(t, conn, addon.Snapshot{Users: users[:6]}, now.Add(5*time.Hour)); rep.Missing != 1 || rep.Disabled != 1 {
		t.Fatalf("missing: %+v", rep)
	}
	eli, err := q.GetUserByUsername(ctx, "eli")
	if err != nil || !eli.Disabled || eli.DirectoryMissingSince.Int64 != now.Add(5*time.Hour).Unix() {
		t.Fatalf("eli: %+v, %v", eli, err)
	}
	// The conflict was recorded, and the local account's deletion clears it.
	cs, _ := q.ListDirectoryConflicts(ctx)
	if len(cs) != 1 || cs[0].WantedName != "alex" || cs[0].LocalID.Int64 != alex.ID {
		t.Fatalf("conflicts: %+v", cs)
	}
	if _, err := q.DeleteUser(ctx, alex.ID); err != nil {
		t.Fatal(err)
	}
	if cs, _ = q.ListDirectoryConflicts(ctx); len(cs) != 0 {
		t.Errorf("conflicts left after the deletion: %+v", cs)
	}
}

// The brake, applied (owner's decision, 2026-11-26): a sync that would
// disable more than 10 % of the enabled directory accounts, and at least 5,
// writes nothing and says so; a snapshot with no account writes nothing;
// "Apply anyway" lifts both.
func TestApplyBrake(t *testing.T) {
	ctx := context.Background()
	conn := openDB(t)
	q := store.New(conn)
	now := time.Unix(1_800_000_000, 0)
	var users []addon.DirectoryUser
	for i := range 50 {
		id := strconv.Itoa(i)
		users = append(users, addon.DirectoryUser{ExternalID: "g-" + id, Username: "user" + id})
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: users}, now); rep.Created != 50 || rep.Held {
		t.Fatalf("first sync: %+v", rep)
	}
	disabled := func() int {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE disabled
			OR directory_missing_since IS NOT NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	seen := func() int64 {
		u, err := q.GetUserByUsername(ctx, "user0")
		if err != nil {
			t.Fatal(err)
		}
		return u.DirectorySeenAt.Int64
	}

	// 6 of 50 gone: over 10 %, held; not even the 44 found are touched.
	rep := applyTx(t, conn, addon.Snapshot{Users: users[:44]}, now.Add(time.Hour))
	if !rep.Held || rep.WouldDisable != 6 || rep.Disabled != 0 || rep.Missing != 0 {
		t.Fatalf("6 of 50: %+v", rep)
	}
	if n := disabled(); n != 0 || seen() != now.Unix() {
		t.Fatalf("a held sync wrote: %d accounts disabled or missing, user0 seen at %d", n, seen())
	}

	// No account at all: held, whatever the count.
	rep = applyTx(t, conn, addon.Snapshot{Groups: []addon.DirectoryGroup{{ExternalID: "gg", Name: "IT"}}}, now.Add(2*time.Hour))
	if !rep.Held || rep.WouldDisable != 50 || rep.GroupsCreated != 1 { // the preview: IT would be created
		t.Fatalf("empty snapshot: %+v", rep)
	}
	if n := disabled(); n != 0 {
		t.Fatalf("an empty snapshot disabled %d accounts", n)
	}
	var it int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM groups WHERE name = 'IT'`).Scan(&it); err != nil || it != 0 {
		t.Fatalf("a held sync created IT: %d, %v", it, err)
	}

	// 5 of 50: 10 %, not more; applied.
	rep = applyTx(t, conn, addon.Snapshot{Users: users[:45]}, now.Add(3*time.Hour))
	if rep.Held || rep.Disabled != 5 || rep.Missing != 5 {
		t.Fatalf("5 of 50: %+v", rep)
	}
	if n := disabled(); n != 5 {
		t.Fatalf("5 of 50: %d accounts disabled", n)
	}

	// Applied anyway by an administrator: the empty snapshot goes through.
	rep = applyForced(t, conn, addon.Snapshot{}, now.Add(4*time.Hour))
	if rep.Held || rep.Disabled != 45 {
		t.Fatalf("forced: %+v", rep)
	}
}

// A SID another row already carries does not fail the sync (owner's plan,
// #303): a new account or group with it is listed "To link" and not
// created, an existing one keeps its own SID, and the rest applies.
func TestApplySIDTaken(t *testing.T) {
	ctx := context.Background()
	conn := openDB(t)
	q := store.New(conn)
	now := time.Unix(1_800_000_000, 0)
	users := []addon.DirectoryUser{
		{ExternalID: "g-lou", Username: "lou", SID: "S-1-5-21-1-1001"},
		{ExternalID: "g-sam", Username: "sam", SID: "S-1-5-21-1-1002"},
		{ExternalID: "g-max", Username: "max", SID: "S-1-5-21-1-1004"},
		{ExternalID: "g-kim", Username: "kim", SID: "S-1-5-21-1-1005"},
	}
	groups := []addon.DirectoryGroup{{ExternalID: "gg-it", Name: "IT", SID: "S-1-5-21-1-2001"}}
	applyTx(t, conn, addon.Snapshot{Users: users, Groups: groups}, now)

	// lou and max are gone (their rows keep their SIDs); a new eli comes
	// with lou's SID, kim with max's, a new group HR with IT's, and noa is
	// new and clean.
	next := []addon.DirectoryUser{
		{ExternalID: "g-sam", Username: "sam", SID: "S-1-5-21-1-1002"},
		{ExternalID: "g-kim", Username: "kim", SID: "S-1-5-21-1-1004"},
		{ExternalID: "g-eli", Username: "eli", SID: "S-1-5-21-1-1001"},
		{ExternalID: "g-noa", Username: "noa", SID: "S-1-5-21-1-1003"},
	}
	gnext := []addon.DirectoryGroup{groups[0], {ExternalID: "gg-hr", Name: "HR", SID: "S-1-5-21-1-2001"}}
	// 2 of 4 gone: over the brake (owner's decision, 2026-11-26), applied
	// anyway.
	rep := applyForced(t, conn, addon.Snapshot{Users: next, Groups: gnext}, now.Add(time.Hour))
	if rep.Held || rep.Created != 1 || rep.Conflicts != 2 || rep.Missing != 2 || rep.GroupsCreated != 0 {
		t.Fatalf("sync with taken SIDs: %+v", rep)
	}
	if _, err := q.GetUserByUsername(ctx, "eli"); err == nil {
		t.Error("eli was created with lou's SID")
	}
	noa, err := q.GetUserByUsername(ctx, "noa")
	if err != nil || noa.DirectorySid.String != "S-1-5-21-1-1003" {
		t.Errorf("noa: %+v, %v", noa, err)
	}
	// kim wanted max's SID, which max's row still holds: kim keeps its own.
	kim, _ := q.GetUserByUsername(ctx, "kim")
	if kim.DirectorySid.String != "S-1-5-21-1-1005" || kim.DirectorySeenAt.Int64 != now.Add(time.Hour).Unix() {
		t.Errorf("kim: SID %q, seen at %d", kim.DirectorySid.String, kim.DirectorySeenAt.Int64)
	}
	cs, _ := q.ListDirectoryConflicts(ctx)
	got := map[string]bool{}
	for _, c := range cs {
		got[c.Kind+" "+c.ExternalID] = true
	}
	if len(cs) != 2 || !got["user g-eli"] || !got["group gg-hr"] {
		t.Errorf("conflicts: %+v", cs)
	}
}

// A snapshot with no account is held even when the count alone would not
// hold it; in a small directory, 2 accounts gone are held, 1 is not.
func TestApplyBrakeEmptySnapshotSmallDirectory(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	users := []addon.DirectoryUser{{ExternalID: "g-1", Username: "lou"}, {ExternalID: "g-2", Username: "sam"},
		{ExternalID: "g-3", Username: "kim"}}
	applyTx(t, conn, addon.Snapshot{Users: users}, now)
	if rep := applyTx(t, conn, addon.Snapshot{}, now.Add(time.Hour)); !rep.Held || rep.WouldDisable != 3 || rep.Disabled != 0 {
		t.Fatalf("empty snapshot, 3 accounts: %+v", rep)
	}
	var n int
	if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM users WHERE disabled`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d accounts disabled (%v)", n, err)
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: users[:1]}, now.Add(2*time.Hour)); !rep.Held || rep.WouldDisable != 2 {
		t.Fatalf("2 of 3 gone: %+v", rep)
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: users[:2]}, now.Add(3*time.Hour)); rep.Held || rep.Disabled != 1 {
		t.Fatalf("1 of 3 gone, under the minimum: %+v", rep)
	}
}

// A sync with nothing new reports no group update: only a group whose name
// or members really changed counts.
func TestApplyCountsOnlyGroupsThatChanged(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	users := []addon.DirectoryUser{
		{ExternalID: "g-lou", Username: "lou"}, {ExternalID: "g-sam", Username: "sam"},
	}
	groups := []addon.DirectoryGroup{
		{ExternalID: "gg-1", Name: "IT", Members: []string{"g-lou"}},
		{ExternalID: "gg-2", Name: "Sales", Members: []string{"g-sam"}},
		{ExternalID: "gg-3", Name: "Ops"},
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: users, Groups: groups}, now); rep.GroupsCreated != 3 || rep.GroupsUpdated != 0 {
		t.Fatalf("first sync: %+v", rep)
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: users, Groups: groups}, now.Add(time.Hour)); rep.GroupsUpdated != 0 {
		t.Fatalf("a sync with no change counted %d group updates", rep.GroupsUpdated)
	}
	// One new member, one rename: two groups changed, the third did not.
	groups[0].Members = []string{"g-lou", "g-sam"}
	groups[1].Name = "Sales team"
	if rep := applyTx(t, conn, addon.Snapshot{Users: users, Groups: groups}, now.Add(2*time.Hour)); rep.GroupsUpdated != 2 {
		t.Fatalf("two changed groups, counted %d", rep.GroupsUpdated)
	}
	if rep := applyTx(t, conn, addon.Snapshot{Users: users, Groups: groups}, now.Add(3*time.Hour)); rep.GroupsUpdated != 0 {
		t.Fatalf("again with no change: %d", rep.GroupsUpdated)
	}
}

// ResolveSIDs tells a disabled account from one the directory no longer
// has: the import lists them, never gives them rights.
func TestResolveSIDsMarksDisabledAndMissing(t *testing.T) {
	conn := openDB(t)
	for _, q := range []string{
		`INSERT INTO users (id, username, directory_sid) VALUES (1, 'active', 'S-1-5-21-1-2-3-1001')`,
		`INSERT INTO users (id, username, directory_sid, disabled) VALUES (2, 'off', 'S-1-5-21-1-2-3-1002', 1)`,
		`INSERT INTO users (id, username, directory_sid, directory_missing_since) VALUES (3, 'gone', 'S-1-5-21-1-2-3-1003', 1700000000)`,
		`INSERT INTO groups (id, name, source, external_id, directory_sid) VALUES (10, 'Present', 'ldap', 'p', 'S-1-5-21-1-2-3-2001')`,
		`INSERT INTO groups (id, name, source, external_id, directory_sid, directory_missing_since) VALUES (11, 'Gone', 'ldap', 'g', 'S-1-5-21-1-2-3-2002', 1700000000)`,
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	sids := []string{"S-1-5-21-1-2-3-1001", "S-1-5-21-1-2-3-1002", "S-1-5-21-1-2-3-1003",
		"S-1-5-21-1-2-3-2001", "S-1-5-21-1-2-3-2002", "S-1-5-21-1-2-3-9999"}
	got, err := ResolveSIDs(t.Context(), store.New(conn), sids)
	if err != nil {
		t.Fatal(err)
	}
	for sid, want := range map[string]string{
		sids[0]: "", sids[1]: "disabled", sids[2]: "missing", sids[3]: "", sids[4]: "missing",
	} {
		if p, ok := got[sid]; !ok || p.Inactive != want {
			t.Errorf("%s: %+v (found %v), want Inactive %q", sid, p, ok, want)
		}
	}
	if _, ok := got[sids[5]]; ok {
		t.Errorf("a SID nobody carries is found: %+v", got[sids[5]])
	}
}
