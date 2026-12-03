package addon_test

import (
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestValidateRefusesViews(t *testing.T) {
	for _, sql := range []string{
		"CREATE VIEW a_notes_v AS SELECT * FROM users;",
		"CREATE TEMP VIEW a_notes_v AS SELECT 1;",
		"CREATE VIEW IF NOT EXISTS main.a_notes_v AS SELECT id FROM a_notes_notes;",
	} {
		refused(t, sql, "-- +goose Up\n"+sql+"\n", "addons do not create views")
	}
}

func TestValidateRefusesVacuum(t *testing.T) {
	refused(t, "vacuum into", "-- +goose Up\n-- +goose NO TRANSACTION\nVACUUM INTO '/tmp/copie.db';\n", "VACUUM")
	refused(t, "vacuum", "-- +goose Up\n-- +goose NO TRANSACTION\nVACUUM;\n", "VACUUM")
}

func TestValidateRefusesExternalContentOutsideTheAddon(t *testing.T) {
	extra := addon.Table{Name: "a_notes_f", Module: "fts5"}
	for _, c := range []struct{ name, args string }{
		{"quoted string", "name, content='nodes', content_rowid='rowid'"},
		{"bare name", "name, content = nodes"},
		{"quoted name", `name, content="users"`},
		{"other addon", "name, content='a_calendar_events'"},
		{"schema name", "name, content='main.nodes'"},
	} {
		sql := "-- +goose Up\nCREATE VIRTUAL TABLE a_notes_f USING fts5(" + c.args + ");\n"
		refused(t, c.name, sql, "takes its content from", extra)
	}

	m := manifest(append(append([]addon.Table(nil), goodTables...), extra)...)
	for _, args := range []string{"name, content='a_notes_notes', content_rowid='id'", "content", "name, content=''", "content, body"} {
		sql := "-- +goose Up\nCREATE VIRTUAL TABLE a_notes_f USING fts5(" + args + ");\n"
		if err := addon.Validate(m, migrations("00001_init.sql", goodUp, "00002_more.sql", sql)); err != nil {
			t.Errorf("fts5(%s) refused: %v", args, err)
		}
	}
}

func TestValidateRefusesUnknownVirtualTableModules(t *testing.T) {
	// The manifest alone: SQLite makes shadow tables for fts3 that the core
	// does not know, so they would stay behind after the erasing.
	m := manifest(addon.Table{Name: "a_notes_old", Module: "fts3"})
	if err := addon.Validate(m, nil); err == nil || !strings.Contains(err.Error(), "unknown module") {
		t.Errorf("fts3 in Tables: got %v, want unknown module", err)
	}
	refused(t, "fts3", "-- +goose Up\nCREATE VIRTUAL TABLE a_notes_old USING fts3(body);\n", `uses module "fts3"`,
		addon.Table{Name: "a_notes_old", Module: "fts3"})
	refused(t, "fts5vocab", "-- +goose Up\nCREATE VIRTUAL TABLE a_notes_v USING fts5vocab(nodes_fts, 'row');\n",
		`uses module "fts5vocab"`, addon.Table{Name: "a_notes_v", Module: "fts5vocab"})
	refused(t, "no module", "-- +goose Up\nCREATE VIRTUAL TABLE a_notes_n;\n", "uses module", addon.Table{Name: "a_notes_n"})
}

func TestValidateRefusesNamingACoreTableOnRename(t *testing.T) {
	refused(t, "rename to core name", "-- +goose Up\nALTER TABLE a_notes_tags RENAME TO nodes2;\n", "not named a_notes_")
	refused(t, "rename to core table", "-- +goose Up\nALTER TABLE a_notes_tags RENAME TO nodes;\n", "not named a_notes_")
}

func TestValidateMigrationsOnlyAdd(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"drop persisted table", "DROP TABLE a_notes_tags;", "is dropped"},
		{"drop if exists", "DROP TABLE IF EXISTS a_notes_notes;", "is dropped"},
		{"drop column", "ALTER TABLE a_notes_notes DROP COLUMN body;", "loses a column"},
		{"drop column quoted", `ALTER TABLE "a_notes_notes" DROP "body";`, "loses a column"},
	} {
		refused(t, c.name, "-- +goose Up\n"+c.sql+"\n", c.want)
	}

	// Up sections may add columns and drop a scratch table they created
	// themselves; Down sections may drop anything of the addon.
	ok := "-- +goose Up\nALTER TABLE a_notes_notes ADD COLUMN extra TEXT;\nCREATE TABLE a_notes_scratch (id INTEGER);\nDROP TABLE a_notes_scratch;\n" +
		"-- +goose Down\nALTER TABLE a_notes_notes DROP COLUMN extra;\nDROP TABLE a_notes_tags;\n"
	if err := addon.Validate(manifest(goodTables...), migrations("00001_init.sql", goodUp, "00002_more.sql", ok)); err != nil {
		t.Errorf("an add with a scratch table and a Down section refused: %v", err)
	}
}
