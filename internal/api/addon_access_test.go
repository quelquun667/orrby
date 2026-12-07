package api

import (
	"database/sql"
	"reflect"
	"testing"

	"github.com/quelquun667/orrby/internal/addonaccess"
	"github.com/quelquun667/orrby/internal/db/store"
)

// serverAddons is fakeAddons where the ids of server are marked ForServer.
type serverAddons struct {
	fakeAddons
	server map[string]bool
}

func (s serverAddons) ForServer(id string) bool { return s.server[id] }

// AddonAllowed reads the rule of a component at each call (#78): everyone
// without a row; otherwise the accounts listed and the members of the
// groups listed; a rule with no entry lets nobody in, administrators
// included. A server component is let in without reading anything, and a
// read error is a refusal, never "allowed". addonGate answers the same.
func TestAddonAllowed(t *testing.T) {
	e := newEnv(t, func(o *Options) {
		o.Addons = serverAddons{server: map[string]bool{"ldap": true}}
	})
	admin := e.setupAdmin()
	var adminID int64
	if err := e.db.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	sam := e.createUser(admin, "sam", false)
	lee := e.createUser(admin, "lee", false)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta'), (8, 'RH')`)
	exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, lee)
	// notes: a chosen rule, sam listed and the group Compta (lee).
	// calendar: a rule with no entry, nobody. reminders: no row, everyone.
	// ldap: a rule that would let nobody in, but ldap serves the server.
	exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('notes', 1), ('calendar', 1), ('ldap', 1)`)
	exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES
		('notes', 'user', ?), ('notes', 'group', 7)`, sam)

	cases := []struct {
		name string
		user int64
		id   string
		want bool
	}{
		{"everyone (no row)", sam, "reminders", true},
		{"everyone, the administrator", adminID, "reminders", true},
		{"chosen rule, the account listed", sam, "notes", true},
		{"chosen rule, the account in a listed group", lee, "notes", true},
		{"chosen rule, the administrator neither listed nor in a group", adminID, "notes", false},
		{"empty rule: nobody", sam, "calendar", false},
		{"empty rule: not the administrator either", adminID, "calendar", false},
		{"a server component, whatever its row", sam, "ldap", true},
	}
	ctx := t.Context()
	gates := map[int64]*addonGate{}
	for _, c := range cases {
		got, err := e.srv.AddonAllowed(ctx, c.user, c.id)
		if err != nil || got != c.want {
			t.Errorf("AddonAllowed: %s: %v, %v; want %v", c.name, got, err, c.want)
		}
		g, ok := gates[c.user]
		if !ok {
			gate, err := e.srv.addonGateFor(ctx, c.user)
			if err != nil {
				t.Fatalf("addonGateFor(%d): %v", c.user, err)
			}
			g, gates[c.user] = &gate, &gate
		}
		if got, err := g.allowed(ctx, c.id); err != nil || got != c.want {
			t.Errorf("addonGate: %s: %v, %v; want %v", c.name, got, err, c.want)
		}
	}

	// A read error is a refusal; a server component reads nothing, so it
	// still answers.
	if err := e.db.Close(); err != nil {
		t.Fatal(err)
	}
	if ok, err := e.srv.AddonAllowed(ctx, sam, "notes"); err == nil || ok {
		t.Errorf("AddonAllowed with the database closed: %v, %v; want false and an error", ok, err)
	}
	if ok, err := e.srv.AddonAllowed(ctx, sam, "reminders"); err == nil || ok {
		t.Errorf("AddonAllowed (no row) with the database closed: %v, %v; want false and an error", ok, err)
	}
	if _, err := e.srv.addonGateFor(ctx, sam); err == nil {
		t.Error("addonGateFor with the database closed: no error")
	}
	if ok, err := e.srv.AddonAllowed(ctx, sam, "ldap"); err != nil || !ok {
		t.Errorf("AddonAllowed of a server component with the database closed: %v, %v; want true", ok, err)
	}
}

// addonAccessFromRows turns the lines of ListAddonAccessRules into rules:
// none, a rule without an entry (nobody), several components.
func TestAddonAccessFromRows(t *testing.T) {
	user := func(id int64) (sql.NullString, sql.NullInt64) {
		return sql.NullString{String: "user", Valid: true}, sql.NullInt64{Int64: id, Valid: true}
	}
	group := func(id int64) (sql.NullString, sql.NullInt64) {
		return sql.NullString{String: "group", Valid: true}, sql.NullInt64{Int64: id, Valid: true}
	}
	row := func(addon string, kind sql.NullString, id sql.NullInt64) store.ListAddonAccessRulesRow {
		return store.ListAddonAccessRulesRow{AddonID: addon, PrincipalType: kind, PrincipalID: id}
	}
	if got := addonAccessFromRows(nil); len(got) != 0 {
		t.Errorf("no line: %v, want no rule (everyone everywhere)", got)
	}
	got := addonAccessFromRows([]store.ListAddonAccessRulesRow{row("calendar", sql.NullString{}, sql.NullInt64{})})
	want := map[string]addonaccess.Rule{"calendar": {Users: []int64{}, Groups: []int64{}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a rule without an entry: %+v, want %+v", got, want)
	}
	if addonaccess.Allowed(got["calendar"], addonaccess.Person{UserID: 1, GroupIDs: []int64{1}}) {
		t.Error("a rule without an entry lets someone in")
	}
	k1, i1 := user(3)
	k2, i2 := group(7)
	k3, i3 := user(5)
	k4, i4 := group(2)
	got = addonAccessFromRows([]store.ListAddonAccessRulesRow{
		row("notes", k1, i1), row("notes", k2, i2), row("notes", k3, i3),
		row("calendar", sql.NullString{}, sql.NullInt64{}),
		row("reminders", k4, i4),
	})
	want = map[string]addonaccess.Rule{
		"notes":     {Users: []int64{3, 5}, Groups: []int64{7}},
		"calendar":  {Users: []int64{}, Groups: []int64{}},
		"reminders": {Users: []int64{}, Groups: []int64{2}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("several components:\n got %+v\nwant %+v", got, want)
	}
	if _, ok := got["videopreviews"]; ok {
		t.Error("a component without a line has a rule")
	}
}

// Each reading of AddonAllowed and of addonGate that fails is a refusal
// with its error, never "allowed" (#78), even when the readings before it
// worked: the account's groups, then the entries of the rule. An account
// listed by name needs no group, so it is still let in without them.
func TestAddonAllowedRefusesOnEachReadError(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	sam := e.createUser(admin, "sam", false)
	lee := e.createUser(admin, "lee", false)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := e.db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO groups (id, name) VALUES (7, 'Compta')`)
	exec(`INSERT INTO group_members (group_id, user_id) VALUES (7, ?)`, lee)
	exec(`INSERT INTO addon_access (addon_id, updated_at) VALUES ('notes', 1)`)
	exec(`INSERT INTO addon_access_entries (addon_id, principal_type, principal_id) VALUES
		('notes', 'user', ?), ('notes', 'group', 7)`, sam)
	ctx := t.Context()

	// The groups cannot be read; the rule can.
	exec(`DROP TABLE group_members`)
	if ok, err := e.srv.AddonAllowed(ctx, lee, "notes"); err == nil || ok {
		t.Errorf("AddonAllowed, the groups unreadable: %v, %v; want false and an error", ok, err)
	}
	gate, err := e.srv.addonGateFor(ctx, lee)
	if err != nil {
		t.Fatalf("addonGateFor, the groups unreadable: %v", err)
	}
	if ok, err := gate.allowed(ctx, "notes"); err == nil || ok {
		t.Errorf("addonGate, the groups unreadable: %v, %v; want false and an error", ok, err)
	}
	if ok, err := e.srv.AddonAllowed(ctx, sam, "notes"); err != nil || !ok {
		t.Errorf("AddonAllowed, listed by name, the groups unreadable: %v, %v; want true", ok, err)
	}

	// The entries of the rule cannot be read; its row can.
	exec(`DROP TABLE addon_access_entries`)
	if ok, err := e.srv.AddonAllowed(ctx, sam, "notes"); err == nil || ok {
		t.Errorf("AddonAllowed, the entries unreadable: %v, %v; want false and an error", ok, err)
	}
}
