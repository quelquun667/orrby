package db

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/db/store"
)

// Migration 41 (1.9.0): what a person shares of a component's objects. It
// only adds: a database of 40 keeps every row and has no share afterwards.
// Its triggers drop the entries naming a deleted account or group, and
// those of a group id taken again; the owner's rows go with the owner.
// Down removes all it added.
func TestAddonSharesMigration(t *testing.T) {
	ctx := t.Context()
	db, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	p, err := newProvider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.UpTo(ctx, 40); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db,
		`INSERT INTO users (id, username, password_hash, is_admin, disabled) VALUES
			(1, 'admin', 'x', 1, 0), (2, 'alex', 'x', 0, 0), (3, 'sam', 'x', 0, 0),
			(4, 'kim', 'x', 0, 0), (5, 'lou', 'x', 0, 1), (6, 'max', 'x', 0, 0)`,
		`INSERT INTO groups (id, name) VALUES (10, 'Compta'), (11, 'Ventes'), (12, 'Club')`,
		`INSERT INTO group_members (group_id, user_id) VALUES (10, 3), (10, 4), (11, 4), (11, 5), (11, 2), (12, 6)`,
		`INSERT INTO addons (id) VALUES ('calendar')`,
	)
	before, cols := tableDump(t, db, nil)
	if _, err := p.UpTo(ctx, 41); err != nil {
		t.Fatal(err)
	}
	after, _ := tableDump(t, db, cols)
	for table, rows := range before {
		if after[table] != rows {
			t.Errorf("table %s changed through the migration:\nbefore\n%s\nafter\n%s", table, rows, after[table])
		}
	}
	if n := count(t, db, `SELECT count(*) FROM addon_shares`); n != 0 {
		t.Errorf("shares after the migration: %d, want none", n)
	}

	rows := func() []string {
		t.Helper()
		return queryStrings(t, db, `SELECT addon_id || ' ' || object_id || ' ' || owner_id || ' ' || principal_type || ' ' || principal_id || ' ' || level
			FROM addon_shares ORDER BY addon_id, object_id, principal_type, principal_id`)
	}
	ins := func(addonID, object string, owner int64, kind string, id int64, level string) string {
		return fmt.Sprintf(`INSERT INTO addon_shares (addon_id, object_id, owner_id, principal_type, principal_id, level, created_at)
			VALUES ('%s', '%s', %d, '%s', %d, '%s', 1)`, addonID, object, owner, kind, id, level)
	}
	mustExec(t, db,
		// alex (2) shares calendar 100 with sam and the group Compta, and
		// calendar 101 with the group Ventes (which alex is in).
		ins("calendar", "100", 2, "user", 3, "read"),
		ins("calendar", "100", 2, "group", 10, "edit"),
		ins("calendar", "101", 2, "group", 11, "read"),
		// sam (3) shares list 7 with alex and with the account of id 10,
		// which a group of the same id must not take away.
		ins("reminders", "7", 3, "user", 2, "edit"),
		ins("reminders", "7", 3, "user", 6, "read"),
		ins("reminders", "8", 3, "group", 12, "read"),
	)
	q := store.New(db)

	// SharedWithUser: kim (4) through Compta (edit) on 100 and through
	// Ventes (read) on 101; sam directly (read) and through Compta (edit)
	// on 100: edit wins; alex's own 101 is not listed for alex; lou (5,
	// turned off) is not filtered here.
	shared := func(addonID string, user int64) string {
		t.Helper()
		got, err := q.SharedWithUser(ctx, store.SharedWithUserParams{AddonID: addonID, UserID: user})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range got {
			out = append(out, fmt.Sprintf("%s:%d:%d", r.ObjectID, r.OwnerID, r.ShareRank))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		addonID string
		user    int64
		want    string
	}{
		{"calendar", 4, "100:2:2 101:2:1"},
		{"calendar", 3, "100:2:2"},
		{"calendar", 2, ""},
		{"calendar", 5, "101:2:1"},
		{"reminders", 2, "7:3:2"},
		{"reminders", 6, "7:3:1 8:3:1"},
		{"reminders", 4, ""},
	} {
		if got := shared(c.addonID, c.user); got != c.want {
			t.Errorf("SharedWithUser(%s, %d) = %q, want %q", c.addonID, c.user, got, c.want)
		}
	}

	// CountAddonSharePeople: 100 reaches sam (directly and through Compta)
	// and kim: 2; 101 reaches kim and lou (off) and alex (the owner): 1.
	people := func(addonID, object string, owner int64) int64 {
		t.Helper()
		n, err := q.CountAddonSharePeople(ctx, store.CountAddonSharePeopleParams{OwnerID: owner, AddonID: addonID, ObjectID: object})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := people("calendar", "100", 2); n != 2 {
		t.Errorf("people of 100 = %d, want 2 (two groups that overlap count once)", n)
	}
	if n := people("calendar", "101", 2); n != 1 {
		t.Errorf("people of 101 = %d, want 1 (the owner in the group and a turned-off account left out)", n)
	}
	if n := people("reminders", "100", 2); n != 0 {
		t.Errorf("people of another addon's 100 = %d, want 0", n)
	}
	// CountSharesOfOwner: alex shares 2 objects reaching sam and kim (lou
	// off, alex itself left out); sam shares 2 reaching alex and max.
	for _, c := range []struct {
		owner           int64
		objects, people int64
	}{{2, 2, 2}, {3, 2, 2}, {4, 0, 0}} {
		got, err := q.CountSharesOfOwner(ctx, c.owner)
		if err != nil || got.Objects != c.objects || got.People != c.people {
			t.Errorf("CountSharesOfOwner(%d) = %+v, %v; want %d objects, %d people", c.owner, got, err, c.objects, c.people)
		}
	}
	// ListAddonShares: groups first, then accounts, with their names.
	list, err := q.ListAddonShares(ctx, store.ListAddonSharesParams{AddonID: "calendar", ObjectID: "100"})
	if err != nil || len(list) != 2 || list[0].PrincipalType != "group" || list[0].Name != "Compta" ||
		list[1].PrincipalType != "user" || list[1].Name != "sam" || list[1].Disabled {
		t.Errorf("ListAddonShares = %+v, %v", list, err)
	}
	if o, err := q.GetAddonShareOwner(ctx, store.GetAddonShareOwnerParams{AddonID: "reminders", ObjectID: "7"}); err != nil || o != 3 {
		t.Errorf("GetAddonShareOwner = %d, %v; want 3", o, err)
	}

	// A named account deleted takes its entries only; a group of the same
	// id keeps its own.
	mustExec(t, db, `DELETE FROM users WHERE id = 6`)
	want := []string{
		"calendar 100 2 group 10 edit", "calendar 100 2 user 3 read", "calendar 101 2 group 11 read",
		"reminders 7 3 user 2 edit", "reminders 8 3 group 12 read",
	}
	if got := rows(); !slices.Equal(got, want) {
		t.Errorf("after a named account is deleted:\n%v\nwant\n%v", got, want)
	}
	// A deleted group takes its entries.
	mustExec(t, db, `DELETE FROM groups WHERE id = 12`)
	want = slices.DeleteFunc(want, func(s string) bool { return s == "reminders 8 3 group 12 read" })
	if got := rows(); !slices.Equal(got, want) {
		t.Errorf("after a group is deleted:\n%v\nwant\n%v", got, want)
	}
	// An entry left for a group id (written by hand) is forgotten when a
	// new group takes that id; an account entry of the same id stays.
	mustExec(t, db,
		ins("reminders", "9", 3, "group", 13, "edit"),
		ins("reminders", "9", 3, "user", 4, "read"),
		`INSERT INTO groups (id, name) VALUES (13, 'Nouveau')`,
	)
	want = append(want, "reminders 9 3 user 4 read")
	slices.Sort(want)
	if got := rows(); !slices.Equal(got, want) {
		t.Errorf("after a new group took id 13:\n%v\nwant\n%v", got, want)
	}
	// The owner deleted takes its rows (cascade).
	mustExec(t, db, `DELETE FROM users WHERE id = 3`)
	want = []string{"calendar 100 2 group 10 edit", "calendar 101 2 group 11 read"}
	if got := rows(); !slices.Equal(got, want) {
		t.Errorf("after the owner sam is deleted (and named in 100):\n%v\nwant\n%v", got, want)
	}

	// The checks.
	for _, s := range []string{
		ins("calendar", "200", 2, "user", 2, "read"),   // the owner names itself
		ins("calendar", "200", 2, "user", 4, "owner"),  // level out of the list
		ins("calendar", "200", 2, "user", 4, "write"),  // level out of the list
		ins("calendar", "200", 2, "role", 4, "read"),   // principal type
		ins("calendar", "200", 2, "user", 0, "read"),   // principal id
		ins("calendar", "", 2, "user", 4, "read"),      // empty object id
		ins("Calendar", "200", 2, "user", 4, "read"),   // addon id
		ins("c", "200", 2, "user", 4, "read"),          // addon id too short
		ins("cal_endar", "200", 2, "user", 4, "read"),  // addon id
		ins("calendar", "200", 99, "user", 4, "read"),  // owner unknown
		ins("calendar", "100", 2, "group", 10, "read"), // twice the same principal
		ins("calendar", strings.Repeat("9", 65), 2, "user", 4, "read"),
	} {
		if _, err := db.ExecContext(ctx, s); err == nil {
			t.Errorf("accepted: %s", s)
		}
	}
	// A group may have the owner's id: only an account entry is refused.
	mustExec(t, db, ins("calendar", "200", 2, "group", 2, "read"))

	if _, err := p.DownTo(ctx, 40); err != nil {
		t.Fatalf("down to 40: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM sqlite_master WHERE name LIKE '%addon_shares%'`); n != 0 {
		t.Errorf("after down: %d objects of migration 41 left", n)
	}
	mustExec(t, db, `DELETE FROM users WHERE id = 2`, `DELETE FROM groups WHERE id = 10`, `INSERT INTO groups (id, name) VALUES (14, 'x')`)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM addon_shares`); n != 0 {
		t.Errorf("shares after down and up: %d", n)
	}
}
