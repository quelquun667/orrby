package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/db/store"
)

// tableDump returns every row of every table of d, by table, each row as
// the quoted values of the columns cols[table] (all the table's columns when
// cols is nil), sorted: two dumps are equal when the data is.
func tableDump(t *testing.T, d *sql.DB, cols map[string][]string) (map[string]string, map[string][]string) {
	t.Helper()
	ctx := context.Background()
	rows, err := d.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	dump, seen := map[string]string{}, map[string][]string{}
	for _, table := range tables {
		c := cols[table]
		if cols == nil {
			crow, err := d.QueryContext(ctx, `SELECT name FROM pragma_table_info(?) ORDER BY cid`, table)
			if err != nil {
				t.Fatal(err)
			}
			for crow.Next() {
				var n string
				if err := crow.Scan(&n); err != nil {
					t.Fatal(err)
				}
				c = append(c, n)
			}
			if err := crow.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if len(c) == 0 {
			continue
		}
		seen[table] = c
		quoted := make([]string, len(c))
		for i, n := range c {
			quoted[i] = fmt.Sprintf(`quote("%s")`, n)
		}
		var s sql.NullString
		//nolint:gosec // G201: names read from sqlite_master and pragma_table_info, in a test
		q := fmt.Sprintf(`SELECT group_concat(r, char(10)) FROM (SELECT %s AS r FROM "%s" ORDER BY r)`,
			strings.Join(quoted, ` || '|' || `), table)
		if err := d.QueryRowContext(ctx, q).Scan(&s); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		dump[table] = s.String
	}
	return dump, seen
}

// The upgrade from 0.5.0 (schema 31) to 32: every row of every table reads
// back the same (settings included: the settings of the teams are not
// written, a key not there reads as its default), the new columns take
// their defaults, and the copy taken before the migration holds the 0.5.0
// database.
func TestTeamsUpgradeFrom31(t *testing.T) {
	ctx := context.Background()
	d, err := Open(filepath.Join(t.TempDir(), "orrby.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	upTo31 := migrationsWhere(func(n string) bool { return n < "00032" }, nil)
	if v, err := migrate(ctx, d, upTo31, t.TempDir(), time.Now, nil); err != nil || v != 31 {
		t.Fatalf("0.5.0: schema %d, %v", v, err)
	}
	// A used team installation of 0.5.0.
	mustExec(t, d,
		`INSERT INTO settings (key, value) VALUES ('audience', 'team'), ('site_name', 'Atelier'),
			('setup_done', 'true'), ('password_links_min_length', '12')`,
		`INSERT INTO users (id, username, password_hash, is_admin, quota_bytes, last_login_at)
			VALUES (1, 'alex', 'h1', 1, NULL, 100), (2, 'sami', 'h2', 0, 5368709120, NULL)`,
		`INSERT INTO groups (id, name) VALUES (1, 'Compta'), (2, 'RH')`,
		`INSERT INTO group_members (group_id, user_id) VALUES (1, 2), (2, 1), (2, 2)`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1), (2, 'Sami', 'managed', 2),
			(3, 'Compta', 'managed', NULL)`,
		`INSERT INTO spaces (id, name, type, root_path, read_only) VALUES (4, 'Films', 'mounted', '/mnt/films', 1)`,
		`INSERT INTO nodes (id, space_id, name, is_dir) VALUES ('d1', 3, 'Factures', 1)`,
		`INSERT INTO nodes (id, space_id, parent_id, name, is_dir, size, mime, object_key)
			VALUES ('f1', 3, 'd1', 'mars.pdf', 0, 1234, 'application/pdf', 'obj-1')`,
		`INSERT INTO acl_entries (space_id, node_id, principal_type, principal_id, level)
			VALUES (3, NULL, 'group', 1, 'write'), (3, 'd1', 'user', 1, 'full')`,
		`INSERT INTO link_permissions VALUES ('user', 2, 'forbidden'), ('group', 2, 'allowed'),
			('group', 99, 'allowed')`,
		`INSERT INTO share_links (kind, token_hash, node_id, created_by, created_at, max_downloads)
			VALUES ('share', zeroblob(32), 'f1', 2, 1700000000, 3)`,
	)
	before, cols := tableDump(t, d, nil)
	objects := schemaObjects(t, d)
	if len(objects) < 40 {
		t.Fatalf("only %d schema objects in 0.5.0", len(objects))
	}
	columns := func(table string) []string {
		return lines(t, d, `SELECT name || ' ' || type || ' ' || "notnull" || ' ' || ifnull(dflt_value, 'NULL') || ' ' || pk
			FROM pragma_table_info('`+table+`') ORDER BY cid`)
	}
	tableColumns := map[string][]string{}
	for name := range objects {
		if table, ok := strings.CutPrefix(name, "table "); ok {
			tableColumns[table] = columns(table)
		}
	}

	backups := t.TempDir()
	if v, err := migrate(ctx, d, embedded(), backups, time.Now, nil); err != nil || v < 32 {
		t.Fatalf("migration from 31: schema %d, %v", v, err)
	}

	after, _ := tableDump(t, d, cols)
	for table, rows := range before {
		if got, ok := after[table]; !ok || got != rows {
			t.Errorf("table %s changed through the upgrade (there: %v):\nbefore\n%s\nafter\n%s", table, ok, rows, got)
		}
	}
	// Every table, index and trigger of 0.5.0 is still there: an index or a
	// trigger the same, a table with the same columns first (ALTER TABLE ADD
	// COLUMN adds after them).
	objectsAfter := schemaObjects(t, d)
	for name, sqlText := range objects {
		got, ok := objectsAfter[name]
		table, isTable := strings.CutPrefix(name, "table ")
		switch {
		case !ok:
			t.Errorf("%s is gone through the upgrade", name)
		case isTable:
			if was, now := tableColumns[table], columns(table); len(now) < len(was) || !slices.Equal(now[:len(was)], was) {
				t.Errorf("%s: columns\n%v\nwere\n%v", name, now, was)
			}
		case got != sqlText:
			t.Errorf("%s changed through the upgrade:\nbefore %s\nafter  %s", name, sqlText, got)
		}
	}
	// No setting of the teams is written (a key not there reads as its
	// default), and one written by hand stays: the settings table is in the
	// loop above.
	if n := count(t, d, `SELECT count(*) FROM settings WHERE key = 'password_links_min_length' AND value = '12'`); n != 1 {
		t.Error("the setting written by hand did not come through")
	}

	// The new columns of the old rows take their defaults.
	if n := count(t, d, `SELECT count(*) FROM users WHERE quota_unlimited = 0 AND quota_alert_percent IS NULL
			AND quota_full_mode IS NULL AND password_changed_at IS NULL AND password_outside_rule_at IS NULL`); n != 2 {
		t.Errorf("accounts with the new defaults: %d of 2", n)
	}
	if n := count(t, d, `SELECT count(*) FROM groups WHERE quota_bytes IS NULL AND quota_unlimited = 0
			AND quota_alert_percent IS NULL AND quota_full_mode IS NULL`); n != 2 {
		t.Errorf("groups with the new defaults: %d of 2", n)
	}
	if n := count(t, d, `SELECT count(*) FROM spaces WHERE quota_bytes IS NULL AND quota_alert_percent IS NULL
			AND quota_full_mode IS NULL AND deleted_at IS NULL`); n != 4 {
		t.Errorf("spaces with the new defaults: %d of 4", n)
	}
	for _, table := range []string{"file_type_rules", "audit_log", "api_tokens"} {
		if n := count(t, d, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("%s: %d rows, want none", table, n)
		}
	}
	// The leftover of a group deleted before 0.6 is not this migration's to
	// delete (it only adds): the insert trigger handles it when the id comes
	// back (TestTeamsGroupIDGivenAgain).
	if n := count(t, d, `SELECT count(*) FROM link_permissions WHERE principal_id = 99`); n != 1 {
		t.Errorf("leftover row: %d", n)
	}

	// The copy taken before the migration is the 0.5.0 database.
	matches, err := filepath.Glob(filepath.Join(backups, "orrby-31-to-*.db"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("copies before the migration: %v, %v", matches, err)
	}
	cp, err := openReadOnly(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cp.Close() }()
	if v := count(t, cp, `SELECT max(version_id) FROM goose_db_version`); v != 31 {
		t.Errorf("the copy is at schema %d, want 31", v)
	}
	copied, _ := tableDump(t, cp, nil)
	if !maps(copied, before) {
		t.Error("the copy does not hold the data of the 0.5.0 database")
	}
	if n := count(t, cp, `SELECT count(*) FROM sqlite_master WHERE name IN ('audit_log', 'api_tokens', 'file_type_rules')`); n != 0 {
		t.Errorf("the copy has %d tables of 0.6", n)
	}
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func teamsDB(t *testing.T) *sql.DB {
	t.Helper()
	d := openTest(t)
	mustExec(t, d,
		`INSERT INTO users (id, username, password_hash) VALUES (1, 'alex', 'h'), (2, 'sami', 'h'), (3, 'ines', 'h')`,
		`INSERT INTO spaces (id, name, type, owner_id) VALUES (1, 'Alex', 'managed', 1), (2, 'Compta', 'managed', NULL)`,
		`INSERT INTO groups (id, name) VALUES (1, 'Compta'), (2, 'RH')`,
	)
	return d
}

// A deleted team space is left out of the quota queries (quotas.sql): not
// listed, not counted, and its quota cannot be set.
func TestTeamsQuotaQueriesSkipDeletedSpaces(t *testing.T) {
	d := teamsDB(t)
	mustExec(t, d, `INSERT INTO spaces (id, name, type, owner_id, deleted_at) VALUES (3, 'Old', 'managed', NULL, 1)`)
	q := store.New(d)
	ctx := t.Context()
	spaces, err := q.ListTeamSpaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(spaces) != 1 || spaces[0].ID != 2 {
		t.Errorf("ListTeamSpaces = %+v, want only Compta", spaces)
	}
	used, err := q.ListTeamSpaceUsedBytes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(used) != 1 || used[0].SpaceID != 2 {
		t.Errorf("ListTeamSpaceUsedBytes = %+v, want only Compta", used)
	}
	ten := sql.NullInt64{Int64: 10, Valid: true}
	if n, err := q.SetSpaceQuota(ctx, store.SetSpaceQuotaParams{ID: 3, QuotaBytes: ten}); err != nil || n != 0 {
		t.Errorf("SetSpaceQuota on a deleted space = %d, %v; want 0 rows", n, err)
	}
	if n, err := q.SetSpaceQuota(ctx, store.SetSpaceQuotaParams{ID: 2, QuotaBytes: ten}); err != nil || n != 1 {
		t.Errorf("SetSpaceQuota on Compta = %d, %v; want 1 row", n, err)
	}
}

// Deleting a person or a group drops what names them by id without a
// foreign key, and nothing else.
func TestTeamsDeleteTriggers(t *testing.T) {
	d := teamsDB(t)
	mustExec(t, d,
		`INSERT INTO link_permissions VALUES ('user', 1, 'allowed'), ('user', 2, 'forbidden'),
			('group', 1, 'forbidden'), ('group', 2, 'allowed')`,
		`INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES
			(2, 'group', 1, 'write'), (2, 'group', 2, 'read'), (2, 'user', 2, 'full')`,
		`INSERT INTO file_type_rules (scope, group_id, kind, pattern, effect, created_at) VALUES ('group', 2, 'extension', 'exe', 'deny', 1)`,
		`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', 2, 'mime', 'video/*', 'deny', 1)`,
		`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at)
			VALUES (2, 'NAS', zeroblob(32), 'read', 1, 2)`,
	)
	mustExec(t, d, `DELETE FROM groups WHERE id = 2`)
	if got := lines(t, d, `SELECT principal_kind || principal_id FROM link_permissions ORDER BY 1`); !slices.Equal(got, []string{"group1", "user1", "user2"}) {
		t.Errorf("after deleting group 2, link_permissions: %v", got)
	}
	if n := count(t, d, `SELECT count(*) FROM file_type_rules WHERE scope = 'group'`); n != 0 {
		t.Errorf("the deleted group's file type rules stay: %d", n)
	}
	mustExec(t, d, `DELETE FROM users WHERE id = 2`)
	if got := lines(t, d, `SELECT principal_kind || principal_id FROM link_permissions ORDER BY 1`); !slices.Equal(got, []string{"group1", "user1"}) {
		t.Errorf("after deleting account 2, link_permissions: %v", got)
	}
	if got := lines(t, d, `SELECT principal_type || principal_id FROM acl_entries ORDER BY 1`); !slices.Equal(got, []string{"group1"}) {
		t.Errorf("acl_entries: %v", got)
	}
	if n := count(t, d, `SELECT count(*) FROM api_tokens`); n != 0 {
		t.Errorf("the deleted account's tokens stay: %d", n)
	}
	mustExec(t, d, `DELETE FROM spaces WHERE id = 2`)
	if n := count(t, d, `SELECT count(*) FROM file_type_rules`); n != 0 {
		t.Errorf("the deleted space's file type rules stay: %d", n)
	}
}

// A group id given again finds nothing of the old group: SQLite gives the
// newest group's id to the next one, and a row left by a database that
// deleted a group before 0.6 is dropped when its id comes back.
func TestTeamsGroupIDGivenAgain(t *testing.T) {
	d := teamsDB(t)
	mustExec(t, d,
		`INSERT INTO link_permissions VALUES ('group', 2, 'allowed')`,
		`INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES (2, 'group', 2, 'full')`,
		`DELETE FROM groups WHERE id = 2`,
		`INSERT INTO groups (name) VALUES ('Stagiaires')`,
	)
	if id := count(t, d, `SELECT id FROM groups WHERE name = 'Stagiaires'`); id != 2 {
		t.Fatalf("the new group got id %d; the test expects SQLite to give 2 again", id)
	}
	if n := count(t, d, `SELECT (SELECT count(*) FROM link_permissions) + (SELECT count(*) FROM acl_entries)`); n != 0 {
		t.Errorf("the new group inherits %d rows of the old one", n)
	}

	// Leftovers without the delete triggers (a database of 0.5.0): written
	// by hand here, then the id comes back.
	mustExec(t, d,
		`INSERT INTO link_permissions VALUES ('group', 3, 'allowed'), ('user', 3, 'forbidden'), ('group', 1, 'forbidden')`,
		`INSERT INTO acl_entries (space_id, principal_type, principal_id, level) VALUES
			(2, 'group', 3, 'full'), (2, 'user', 3, 'read'), (2, 'group', 1, 'read')`,
		`INSERT INTO groups (name) VALUES ('Direction')`,
	)
	if id := count(t, d, `SELECT id FROM groups WHERE name = 'Direction'`); id != 3 {
		t.Fatalf("the new group got id %d, want 3", id)
	}
	if got := lines(t, d, `SELECT principal_kind || principal_id FROM link_permissions ORDER BY 1`); !slices.Equal(got, []string{"group1", "user3"}) {
		t.Errorf("link_permissions: %v; want the other group's and the person's under the same id kept", got)
	}
	if got := lines(t, d, `SELECT principal_type || principal_id FROM acl_entries ORDER BY 1`); !slices.Equal(got, []string{"group1", "user3"}) {
		t.Errorf("acl_entries: %v", got)
	}
}

// A line of the audit log is never changed; the retention purge deletes.
func TestTeamsAuditLogIsAppendOnly(t *testing.T) {
	d := teamsDB(t)
	mustExec(t, d, `INSERT INTO audit_log (at, actor_id, actor_name, action) VALUES (1, 1, 'alex', 'auth.login')`)
	for _, q := range []string{
		`UPDATE audit_log SET actor_name = 'sami'`,
		`UPDATE audit_log SET at = 2`,
		`UPDATE audit_log SET details = '{}'`,
	} {
		if _, err := d.ExecContext(context.Background(), q); err == nil || !strings.Contains(err.Error(), "never changed") {
			t.Errorf("%s: %v", q, err)
		}
	}
	mustExec(t, d, `DELETE FROM audit_log WHERE at < 2`)
	if n := count(t, d, `SELECT count(*) FROM audit_log`); n != 0 {
		t.Errorf("the purge left %d lines", n)
	}
}

// The settings of the teams refuse a value outside their rules, on an
// insert and on SetSetting's upsert; other keys are not concerned.
func TestTeamsSettingsRules(t *testing.T) {
	d := teamsDB(t)
	ctx := context.Background()
	set := func(key, value string) error {
		_, err := d.ExecContext(ctx, `INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
		return err
	}
	for _, c := range []struct {
		key, value string
		ok         bool
	}{
		{"password_accounts_min_length", "8", true},
		{"password_accounts_min_length", "128", true},
		{"password_accounts_min_length", "7", false},
		{"password_accounts_min_length", "129", false},
		{"password_accounts_min_length", "", false},
		{"password_accounts_min_length", "10a", false},
		{"password_accounts_min_length", "-10", false},
		{"password_accounts_min_length", "0012", false},
		{"password_links_min_length", "1e2", false},
		{"password_links_min_length", "12", true},
		{"password_accounts_upper", "1", true},
		{"password_links_special", "0", true},
		{"password_links_digit", "true", false},
		{"password_accounts_lower", "2", false},
		{"password_flag_outside_rule", "0", true},
		{"password_flag_outside_rule", "", false},
		{"audit_retention_days", "30", true},
		{"audit_retention_days", "3650", true},
		{"audit_retention_days", "29", false},
		{"audit_retention_days", "3651", false},
		{"quota_alert_percent", "1", true},
		{"quota_alert_percent", "100", true},
		{"quota_alert_percent", "0", false},
		{"quota_alert_percent", "101", false},
		{"quota_full_mode", "warn", true},
		{"quota_full_mode", "block", true},
		{"quota_full_mode", "Block", false},
		{"quota_default_bytes", "0", true},
		{"quota_default_bytes", "5368709120", true},
		{"quota_default_bytes", "999999999999999", true},
		{"quota_default_bytes", "1000000000000000", false},
		{"quota_default_bytes", "-1", false},
		{"quota_default_bytes", "", false},
		{"site_name", "anything at all", true},
	} {
		err := set(c.key, c.value)
		if (err == nil) != c.ok {
			t.Errorf("%s = %q: %v, want accepted %v", c.key, c.value, err, c.ok)
		}
	}
	// A plain UPDATE is held to the same rules, and a refused change keeps
	// the value.
	if _, err := d.ExecContext(ctx, `UPDATE settings SET value = '5' WHERE key = 'password_links_min_length'`); err == nil {
		t.Error("an UPDATE to 5 characters passed")
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM settings WHERE key = 'quota_full_mode'`); err != nil {
		t.Fatal(err)
	}
	if err := set("quota_full_mode", "ignore"); err == nil {
		t.Error("an INSERT of a new row passed")
	}
	if n := count(t, d, `SELECT count(*) FROM settings WHERE key = 'password_links_min_length' AND value = '12'`); n != 1 {
		t.Error("a refused change changed the value")
	}
	// Renaming a key onto a key of the teams, without touching the value,
	// is held to the rules of the new key.
	mustExec(t, d, `DELETE FROM settings WHERE key = 'audit_retention_days'`,
		`INSERT INTO settings (key, value) VALUES ('x_tmp', 'abc')`)
	_, err := d.ExecContext(ctx, `UPDATE settings SET key = 'audit_retention_days' WHERE key = 'x_tmp'`)
	if err == nil || !strings.Contains(err.Error(), "invalid value for a teams setting") {
		t.Errorf("a key renamed onto audit_retention_days with the value abc: %v", err)
	}
	if _, err := d.ExecContext(ctx, `UPDATE settings SET key = 'x_other' WHERE key = 'x_tmp'`); err != nil {
		t.Errorf("a key renamed onto a key of no rule: %v", err)
	}
}

// The CHECK constraints of 00032: each statement is accepted or refused as
// said.
func TestTeamsChecks(t *testing.T) {
	d := teamsDB(t)
	ctx := context.Background()
	mustExec(t, d, `INSERT INTO spaces (id, name, type, root_path) VALUES (3, 'Films', 'mounted', '/mnt/films')`)
	for _, c := range []struct {
		q  string
		ok bool
	}{
		// Quotas of people.
		{`UPDATE users SET quota_unlimited = 1 WHERE id = 1`, true},
		{`UPDATE users SET quota_unlimited = 1, quota_bytes = 10 WHERE id = 1`, false},
		{`UPDATE users SET quota_unlimited = 2 WHERE id = 2`, false},
		{`UPDATE users SET quota_alert_percent = 0 WHERE id = 2`, false},
		{`UPDATE users SET quota_alert_percent = 100, quota_full_mode = 'warn' WHERE id = 2`, true},
		{`UPDATE users SET quota_full_mode = 'stop' WHERE id = 2`, false},
		// Quotas of groups.
		{`UPDATE groups SET quota_bytes = 0 WHERE id = 1`, true},
		{`UPDATE groups SET quota_bytes = -1 WHERE id = 1`, false},
		{`UPDATE groups SET quota_unlimited = 1 WHERE id = 1`, false},
		{`UPDATE groups SET quota_unlimited = 1, quota_bytes = NULL WHERE id = 2`, true},
		{`UPDATE groups SET quota_alert_percent = 101 WHERE id = 2`, false},
		{`UPDATE groups SET quota_full_mode = 'warn' WHERE id = 2`, true},
		// Quotas of spaces: a team space only.
		{`UPDATE spaces SET quota_bytes = 1000 WHERE id = 2`, true},
		{`UPDATE spaces SET quota_bytes = 1000 WHERE id = 1`, false},
		{`UPDATE spaces SET quota_bytes = 1000 WHERE id = 3`, false},
		{`UPDATE spaces SET quota_bytes = -5 WHERE id = 2`, false},
		{`UPDATE spaces SET quota_alert_percent = 80, quota_full_mode = 'block' WHERE id = 1`, true},
		{`UPDATE spaces SET quota_alert_percent = 120 WHERE id = 2`, false},
		{`UPDATE spaces SET owner_id = 3 WHERE id = 2`, false}, // a team space with a quota gets no owner
		// Soft delete: a team space only, and restored by NULL.
		{`UPDATE spaces SET deleted_at = 5 WHERE id = 2`, true},
		{`UPDATE spaces SET deleted_at = NULL WHERE id = 2`, true},
		{`UPDATE spaces SET deleted_at = 5 WHERE id = 1`, false},
		{`UPDATE spaces SET deleted_at = 5 WHERE id = 3`, false},
		// File type rules.
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 1)`, true},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe', 'deny', 2)`, false},
		{`INSERT INTO file_type_rules (scope, group_id, kind, pattern, effect, created_at) VALUES ('group', 1, 'extension', 'exe', 'allow', 1)`, true},
		{`INSERT INTO file_type_rules (scope, group_id, kind, pattern, effect, created_at) VALUES ('group', 1, 'extension', 'exe', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', 2, 'extension', 'tar.gz', 'deny', 1)`, true},
		{`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', 2, 'mime', 'video/*', 'deny', 1)`, true},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'mime', 'application/x-msdownload', 'deny', 1)`, true},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'EXE', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', '.exe', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'ex/e', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', ' bat', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', '', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'mime', 'video', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'mime', '/mp4', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'exe', 'exe', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'com', 'block', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('group', 'extension', 'com', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, group_id, kind, pattern, effect, created_at) VALUES ('server', 1, 'extension', 'com', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, group_id, space_id, kind, pattern, effect, created_at) VALUES ('space', 1, 2, 'extension', 'com', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, group_id, kind, pattern, effect, created_at) VALUES ('group', 42, 'extension', 'com', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', 'exe.', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', '` + strings.Repeat("a", 32) + `', 'deny', 1)`, true},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'extension', '` + strings.Repeat("b", 33) + `', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, kind, pattern, effect, created_at) VALUES ('server', 'mime', 'video/', 'deny', 1)`, false},
		// A rule of scope space names a team space: neither a personal (1)
		// nor a mounted (3) one, on insert or on update.
		{`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', 1, 'extension', 'iso', 'deny', 1)`, false},
		{`INSERT INTO file_type_rules (scope, space_id, kind, pattern, effect, created_at) VALUES ('space', 3, 'extension', 'iso', 'deny', 1)`, false},
		{`UPDATE file_type_rules SET space_id = 1 WHERE pattern = 'tar.gz'`, false},
		{`UPDATE file_type_rules SET space_id = 3 WHERE pattern = 'tar.gz'`, false},
		{`UPDATE file_type_rules SET space_id = 2, effect = 'allow' WHERE pattern = 'tar.gz'`, true},
		// The audit log.
		{`INSERT INTO audit_log (at, action) VALUES (1, 'auth.login_failed')`, true},
		{`INSERT INTO audit_log (at, action) VALUES (1, 'login')`, false},
		{`INSERT INTO audit_log (at, action) VALUES (1, 'Auth.Login')`, false},
		{`INSERT INTO audit_log (at, action) VALUES (1, 'auth.login;drop')`, false},
		{`INSERT INTO audit_log (at, action, target_kind, target_id, target_label) VALUES (1, 'group.delete', 'group', '2', 'RH')`, true},
		{`INSERT INTO audit_log (at, action, target_kind) VALUES (1, 'group.delete', 'planet')`, false},
		{`INSERT INTO audit_log (at, action, target_id) VALUES (1, 'group.delete', '2')`, false},
		{`INSERT INTO audit_log (at, action, target_label) VALUES (1, 'group.delete', 'RH')`, false},
		{`INSERT INTO audit_log (at, action, area) VALUES (1, 'group.delete', 'auth')`, false}, // area is computed
		{`INSERT INTO audit_log (at, action, details) VALUES (1, 'user.quota', '{"old":1,"new":2}')`, true},
		{`INSERT INTO audit_log (at, action, details) VALUES (1, 'user.quota', 'not json')`, false},
		{`INSERT INTO audit_log (at, action, details) VALUES (1, 'user.quota', '[1,2]')`, false},
		{`INSERT INTO audit_log (at, action, details) VALUES (1, 'user.quota', '{"a":"` + strings.Repeat("x", 4100) + `"}')`, false},
		{`INSERT INTO audit_log (at, action, actor_name) VALUES (1, 'auth.login', '` + strings.Repeat("é", 65) + `')`, false},
		{`INSERT INTO audit_log (at, action, ip) VALUES (1, 'auth.login', '` + strings.Repeat("1", 65) + `')`, false},
		// API tokens.
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'NAS', zeroblob(32), 'read', 0, 31622400)`, true},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'NAS 2', zeroblob(32), 'read', 0, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'NAS', x'01', 'read', 0, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'NAS', randomblob(32), 'read', 0, 31622401)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'NAS', randomblob(32), 'read', 10, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'NAS', randomblob(32), 'admin', 0, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, 'Sync', randomblob(32), 'read_write', 0, 10)`, true},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, '', randomblob(32), 'read', 0, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, ' NAS', randomblob(32), 'read', 0, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (1, '` + strings.Repeat("n", 81) + `', randomblob(32), 'read', 0, 10)`, false},
		{`INSERT INTO api_tokens (user_id, name, token_hash, scope, created_at, expires_at) VALUES (42, 'NAS', randomblob(32), 'read', 0, 10)`, false},
	} {
		_, err := d.ExecContext(ctx, c.q)
		if (err == nil) != c.ok {
			t.Errorf("%s\n  error %v, want accepted %v", c.q, err, c.ok)
		}
	}
}

// lines returns the first column of every row of q.
func lines(t *testing.T, d *sql.DB, q string) []string {
	t.Helper()
	rows, err := d.QueryContext(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// The area of a line is the part of its action before the dot.
func TestTeamsAuditArea(t *testing.T) {
	d := teamsDB(t)
	mustExec(t, d, `INSERT INTO audit_log (at, action) VALUES (1, 'auth.login_failed'), (1, 'setting.file_type_add')`)
	if got := strings.Join(lines(t, d, `SELECT area FROM audit_log ORDER BY id`), ","); got != "auth,setting" {
		t.Errorf("areas: %s", got)
	}
}

// DeleteSetting, RevokeAPITokensOfUser and PurgeAPITokens.
func TestTeamsSettingAndTokenQueries(t *testing.T) {
	d := teamsDB(t)
	ctx := context.Background()
	q := store.New(d)
	if err := q.SetSetting(ctx, store.SetSettingParams{Key: "quota_default_bytes", Value: "1000"}); err != nil {
		t.Fatal(err)
	}
	if n, err := q.DeleteSetting(ctx, "quota_default_bytes"); err != nil || n != 1 {
		t.Fatalf("delete: %d, %v", n, err)
	}
	if _, err := q.GetSetting(ctx, "quota_default_bytes"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("the key reads back: %v", err)
	}
	if n, err := q.DeleteSetting(ctx, "quota_default_bytes"); err != nil || n != 0 {
		t.Errorf("a second delete: %d, %v", n, err)
	}

	// Tokens: 1 expired at 100, 2 revoked at 50, 3 revoked at 500, 4 and 5
	// valid, 6 of another account.
	mustExec(t, d, `INSERT INTO api_tokens (id, user_id, name, token_hash, scope, created_at, expires_at, revoked_at) VALUES
		(1, 1, 'a', randomblob(32), 'read', 0, 100, NULL),
		(2, 1, 'b', randomblob(32), 'read', 0, 1000000, 50),
		(3, 1, 'c', randomblob(32), 'read', 0, 1000000, 500),
		(4, 1, 'd', randomblob(32), 'read', 0, 1000000, NULL),
		(5, 1, 'e', randomblob(32), 'read_write', 0, 1000000, NULL),
		(6, 2, 'f', randomblob(32), 'read', 0, 1000000, NULL)`)
	if n, err := q.RevokeAPITokensOfUser(ctx, store.RevokeAPITokensOfUserParams{RevokedAt: sql.NullInt64{Int64: 300, Valid: true}, UserID: 1}); err != nil || n != 3 {
		t.Errorf("revoke the tokens of account 1: %d, %v; want 3 (1, 4, 5)", n, err)
	}
	if got := strings.Join(lines(t, d, `SELECT id || ':' || revoked_at FROM api_tokens WHERE user_id = 1 ORDER BY id`), " "); got != "1:300 2:50 3:500 4:300 5:300" {
		t.Errorf("revoked: %s (the dates of 2 and 3 stay, 6 is not touched)", got)
	}
	if n, err := q.PurgeAPITokens(ctx, 200); err != nil || n != 2 {
		t.Errorf("purge before 200: %d, %v; want 2 (1 expired, 2 revoked)", n, err)
	}
	if got := strings.Join(lines(t, d, `SELECT id FROM api_tokens ORDER BY id`), ","); got != "3,4,5,6" {
		t.Errorf("tokens left: %s", got)
	}
}
