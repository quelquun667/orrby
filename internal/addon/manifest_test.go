package addon_test

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/quelquun667/orrby/internal/addon"
)

func manifest(tables ...addon.Table) addon.Manifest {
	return addon.Manifest{
		ID:             "notes",
		NameKey:        "addon_notes_name",
		DescriptionKey: "addon_notes_description",
		Version:        "1.2.3",
		Tables:         tables,
	}
}

func migrations(files ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for i := 0; i+1 < len(files); i += 2 {
		fsys[files[i]] = &fstest.MapFile{Data: []byte(files[i+1])}
	}
	return fsys
}

const goodUp = `-- +goose Up
CREATE TABLE a_notes_notes (
    id    INTEGER PRIMARY KEY,
    owner INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    body  TEXT NOT NULL DEFAULT 'REFERENCES nodes(id)' -- REFERENCES spaces(id)
);
/* INSERT INTO nodes VALUES (1) */
CREATE TABLE a_notes_tags (
    note_id INTEGER NOT NULL REFERENCES a_notes_notes (id) ON DELETE CASCADE ON UPDATE CASCADE,
    "references" TEXT,
    PRIMARY KEY (note_id, "references")
);
CREATE INDEX a_notes_notes_owner ON a_notes_notes (owner);
CREATE VIRTUAL TABLE a_notes_fts USING fts5(body, tokenize = 'trigram remove_diacritics 1');
-- +goose StatementBegin
CREATE TRIGGER a_notes_notes_ai AFTER INSERT ON a_notes_notes BEGIN
    INSERT OR REPLACE INTO a_notes_fts (rowid, body) VALUES (new.id, new.body);
    UPDATE a_notes_tags SET "references" = replace("references", 'x', 'y') WHERE note_id = new.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER a_notes_notes_au AFTER UPDATE OF body ON a_notes_notes BEGIN
    DELETE FROM a_notes_fts WHERE rowid = old.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE a_notes_fts;
DROP TABLE a_notes_tags;
DROP TABLE a_notes_notes;
`

var goodTables = []addon.Table{
	{Name: "a_notes_notes"},
	{Name: "a_notes_tags"},
	{Name: "a_notes_fts", Module: "fts5"},
}

func TestValidateAcceptsAWellFormedAddon(t *testing.T) {
	m := manifest(goodTables...)
	m.Requires = []string{"calendar"}
	m.Idle = addon.IdleCost{MemoryBytes: 1 << 20, Tasks: 1}
	if err := addon.Validate(m, migrations("00001_init.sql", goodUp)); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := addon.Validate(manifest(), nil); err != nil {
		t.Fatalf("Validate without tables: %v", err)
	}
}

func TestValidateIDs(t *testing.T) {
	for _, id := range []string{"ab", "notes", "a1", "videopreviews", strings.Repeat("a", 24)} {
		m := manifest()
		m.ID = id
		if err := addon.Validate(m, nil); err != nil {
			t.Errorf("id %q refused: %v", id, err)
		}
	}
	for _, id := range []string{"", "a", "Notes", "1notes", "my_notes", "my-notes", "notes ", " notes", "notés", strings.Repeat("a", 25), "notes\n"} {
		m := manifest()
		m.ID = id
		err := addon.Validate(m, nil)
		if !errors.Is(err, addon.ErrInvalidManifest) || !strings.Contains(err.Error(), "id") {
			t.Errorf("id %q: got %v, want an invalid id error", id, err)
		}
	}
}

func TestValidateManifestFields(t *testing.T) {
	cases := map[string]func(*addon.Manifest){
		"empty name key":    func(m *addon.Manifest) { m.NameKey = "" },
		"bad description":   func(m *addon.Manifest) { m.DescriptionKey = "Addon Notes" },
		"version":           func(m *addon.Manifest) { m.Version = "1.2" },
		"version leading 0": func(m *addon.Manifest) { m.Version = "01.2.3" },
		"requires itself":   func(m *addon.Manifest) { m.Requires = []string{"notes"} },
		"requires twice":    func(m *addon.Manifest) { m.Requires = []string{"ldap", "ldap"} },
		"requires bad id":   func(m *addon.Manifest) { m.Requires = []string{"LDAP"} },
		"negative idle":     func(m *addon.Manifest) { m.Idle.Tasks = -1 },
		"unknown module":    func(m *addon.Manifest) { m.Tables = []addon.Table{{Name: "a_notes_x", Module: "csv"}} },
		"tables without migrations": func(m *addon.Manifest) {
			m.Tables = []addon.Table{{Name: "a_notes_x"}}
		},
	}
	for name, change := range cases {
		m := manifest()
		change(&m)
		if err := addon.Validate(m, nil); !errors.Is(err, addon.ErrInvalidManifest) {
			t.Errorf("%s: got %v, want ErrInvalidManifest", name, err)
		}
	}
}

func TestValidateTableNames(t *testing.T) {
	for _, name := range []string{
		"notes_notes", "a_note_notes", "a_notesx", "a_notes_", "A_notes_x", "a_notes_X",
		"a_notes_goose_db_version", "a_calendar_events", "main.a_notes_x",
	} {
		m := manifest(addon.Table{Name: name})
		err := addon.Validate(m, migrations("1_a.sql", "-- +goose Up\nCREATE TABLE "+name+" (id INTEGER);\n"))
		if !errors.Is(err, addon.ErrInvalidManifest) || !strings.Contains(err.Error(), name) {
			t.Errorf("table %q: got %v, want it refused", name, err)
		}
	}
	m := manifest(addon.Table{Name: "a_notes_fts", Module: "fts5"}, addon.Table{Name: "a_notes_fts_data"})
	if err := addon.Validate(m, nil); err == nil || !strings.Contains(err.Error(), "shadow") {
		t.Errorf("shadow collision: got %v", err)
	}
	m = manifest(addon.Table{Name: "a_notes_x"}, addon.Table{Name: "a_notes_x"})
	if err := addon.Validate(m, nil); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("duplicate table: got %v", err)
	}
}

// refused runs Validate on one Up section after the good migration and
// wants an error mentioning want.
func refused(t *testing.T, name, sql, want string, extra ...addon.Table) {
	t.Helper()
	m := manifest(append(append([]addon.Table(nil), goodTables...), extra...)...)
	err := addon.Validate(m, migrations("00001_init.sql", goodUp, "00002_more.sql", sql))
	if !errors.Is(err, addon.ErrInvalidManifest) || !strings.Contains(err.Error(), want) {
		t.Errorf("%s: got %v, want an error with %q", name, err, want)
	}
}

func TestValidateRefusesForeignKeysToTheCore(t *testing.T) {
	up := "-- +goose Up\nCREATE TABLE a_notes_more (id INTEGER, ref TEXT %s);\n"
	extra := addon.Table{Name: "a_notes_more"}
	for _, c := range []struct{ name, clause, want string }{
		{"nodes", "REFERENCES nodes (id) ON DELETE CASCADE", `core table "nodes"`},
		{"quoted nodes", `REFERENCES "nodes" (id)`, `core table "nodes"`},
		{"bracketed spaces", "REFERENCES [spaces] (id)", `core table "spaces"`},
		{"schema nodes", "REFERENCES main.nodes (id)", `core table "nodes"`},
		{"upper case", "REFERENCES NODES(ID)", `core table "nodes"`},
		{"node_links", "REFERENCES node_links (id)", `core table "node_links"`},
		{"other addon", "REFERENCES a_calendar_events (id)", `core table "a_calendar_events"`},
		{"users no cascade", "REFERENCES users (id)", "ON DELETE CASCADE"},
		{"users set null", "REFERENCES users (id) ON DELETE SET NULL", "ON DELETE CASCADE"},
		{"users other column", "REFERENCES users (username) ON DELETE CASCADE", "users(id)"},
		{"users no column", "REFERENCES users ON DELETE CASCADE", "users(id)"},
		{"temp schema", "REFERENCES temp.a_notes_notes (id)", `schema "temp"`},
	} {
		refused(t, c.name, strings.Replace(up, "%s", c.clause, 1), c.want, extra)
	}
	refused(t, "table constraint", "-- +goose Up\nCREATE TABLE a_notes_more (id INTEGER, n TEXT, FOREIGN KEY (n) REFERENCES nodes (id));\n",
		`core table "nodes"`, extra)
	refused(t, "down section", "-- +goose Up\nSELECT 1;\n-- +goose Down\nCREATE TABLE a_notes_old (n TEXT REFERENCES nodes (id));\n",
		`core table "nodes"`)

	ok := strings.Replace(up, "%s", "REFERENCES users(id) ON UPDATE CASCADE ON DELETE CASCADE", 1)
	m := manifest(append(append([]addon.Table(nil), goodTables...), extra)...)
	if err := addon.Validate(m, migrations("00001_init.sql", goodUp, "00002_more.sql", ok)); err != nil {
		t.Errorf("users(id) with ON DELETE CASCADE refused: %v", err)
	}
}

func TestValidateRefusesTouchingTheCore(t *testing.T) {
	for _, c := range []struct{ name, sql, want string }{
		{"trigger on nodes", "CREATE TRIGGER a_notes_t AFTER DELETE ON nodes BEGIN SELECT 1; END;", `"nodes"`},
		{"write in trigger", "CREATE TRIGGER a_notes_t AFTER INSERT ON a_notes_notes BEGIN INSERT INTO node_links (addon_id) VALUES ('notes'); END;", `"node_links"`},
		{"update users", "UPDATE users SET is_admin = 1;", `"users"`},
		{"update or replace", "UPDATE OR REPLACE nodes SET name = 'x';", `"nodes"`},
		{"delete users", "DELETE FROM users;", `"users"`},
		{"replace into", "REPLACE INTO secrets (name) VALUES ('x');", `"secrets"`},
		{"alter core", "ALTER TABLE users ADD COLUMN note TEXT;", `"users"`},
		{"rename to core", "ALTER TABLE a_notes_tags RENAME TO tags;", `"tags"`},
		{"drop core", "DROP TABLE IF EXISTS nodes;", `"nodes"`},
		{"index on core", "CREATE INDEX a_notes_i ON nodes (name);", `"nodes"`},
		{"index name", "CREATE INDEX notes_i ON a_notes_notes (id);", `"notes_i"`},
		{"view name", "CREATE VIEW v AS SELECT 1;", `"v"`},
		{"version table", "DELETE FROM a_notes_goose_db_version;", "a_notes_goose_db_version"},
		{"pragma", "PRAGMA foreign_keys = OFF;", "PRAGMA"},
		{"attach", "ATTACH DATABASE 'x.db' AS x;", "ATTACH"},
		{"temp table", "CREATE TEMP TABLE scratch (x);", `"scratch"`},
	} {
		refused(t, c.name, "-- +goose Up\n"+c.sql+"\n", c.want)
	}
}

func TestValidateComparesTablesWithMigrations(t *testing.T) {
	refused(t, "created not listed", "-- +goose Up\nCREATE TABLE a_notes_extra (id INTEGER);\n", "Tables does not list")
	refused(t, "listed not created", "-- +goose Up\nSELECT 1;\n", "no migration creates it", addon.Table{Name: "a_notes_ghost"})
	refused(t, "module mismatch", "-- +goose Up\nCREATE VIRTUAL TABLE a_notes_geo USING rtree(id, x0, x1);\n", "module", addon.Table{Name: "a_notes_geo", Module: "fts5"})
	refused(t, "created in down only", "-- +goose Up\nSELECT 1;\n-- +goose Down\nCREATE TABLE a_notes_old (id INTEGER);\n", "no migration creates it", addon.Table{Name: "a_notes_old"})

	rename := "-- +goose Up\nCREATE TABLE a_notes_tmp (id INTEGER);\nALTER TABLE a_notes_tmp RENAME TO a_notes_final;\n" +
		"CREATE TABLE a_notes_gone (id INTEGER);\nDROP TABLE a_notes_gone;\n"
	m := manifest(append(append([]addon.Table(nil), goodTables...), addon.Table{Name: "a_notes_final"})...)
	if err := addon.Validate(m, migrations("00001_init.sql", goodUp, "00002_rebuild.sql", rename)); err != nil {
		t.Errorf("rebuild through a renamed table refused: %v", err)
	}
}

func TestValidateMigrationFiles(t *testing.T) {
	m := manifest(goodTables...)
	for name, fsys := range map[string]fstest.MapFS{
		"not sql":       migrations("00001_init.sql", goodUp, "README.md", "hi"),
		"no version":    migrations("init.sql", goodUp),
		"version 0":     migrations("0_init.sql", goodUp),
		"same version":  migrations("00001_init.sql", goodUp, "1_again.sql", "-- +goose Up\nSELECT 1;\n"),
		"subdirectory":  {"00001_init.sql": {Data: []byte(goodUp)}, "sub/2_x.sql": {Data: []byte("SELECT 1;")}},
		"unreadable fs": {},
	} {
		err := addon.Validate(m, fsys)
		if !errors.Is(err, addon.ErrInvalidManifest) {
			t.Errorf("%s: got %v, want ErrInvalidManifest", name, err)
		}
	}
}

func TestOwns(t *testing.T) {
	m := manifest(goodTables...)
	for _, name := range []string{"a_notes_notes", "A_NOTES_TAGS", "a_notes_fts", "a_notes_fts_data", "a_notes_fts_idx",
		"a_notes_fts_content", "a_notes_fts_docsize", "a_notes_fts_config", "a_notes_goose_db_version"} {
		if !m.Owns(name) {
			t.Errorf("Owns(%q) = false", name)
		}
	}
	for _, name := range []string{"a_notes_notes_data", "a_notes_other", "nodes", "a_notes_fts_segments", "a_notesx_fts"} {
		if m.Owns(name) {
			t.Errorf("Owns(%q) = true", name)
		}
	}
}

func TestSecretName(t *testing.T) {
	got, err := addon.SecretName("ldap", "bind_password")
	if err != nil || got != "addon.ldap.bind_password" {
		t.Fatalf("SecretName = %q, %v", got, err)
	}
	for _, c := range [][2]string{{"LDAP", "x"}, {"ldap", ""}, {"ldap", "Password"}, {"ldap", "../x"}, {"ldap", strings.Repeat("x", 34)}} {
		if _, err := addon.SecretName(c[0], c[1]); err == nil {
			t.Errorf("SecretName(%q, %q) accepted", c[0], c[1])
		}
	}
	long, err := addon.SecretName(strings.Repeat("a", 24), strings.Repeat("x", 33))
	if err != nil || len(long) > 64 {
		t.Errorf("longest secret name %q (%d), %v", long, len(long), err)
	}
}

// A menu entry opens a page of its own addon, with a message key and an
// icon name; anything else is refused.
func TestValidateMenu(t *testing.T) {
	good := addon.MenuEntry{ID: "notes", LabelKey: "addon_notes_menu", Path: "/a/notes", Icon: "notebook-pen"}
	m := manifest()
	m.Menu = []addon.MenuEntry{good, {ID: "archive", LabelKey: "addon_notes_archive", Path: "/a/notes/archive/2026", Icon: "archive"}}
	if err := addon.Validate(m, nil); err != nil {
		t.Fatalf("a good menu refused: %v", err)
	}
	cases := map[string]func(*addon.MenuEntry){
		"empty id":          func(e *addon.MenuEntry) { e.ID = "" },
		"bad id":            func(e *addon.MenuEntry) { e.ID = "Notes" },
		"bad label key":     func(e *addon.MenuEntry) { e.LabelKey = "Notes" },
		"empty icon":        func(e *addon.MenuEntry) { e.Icon = "" },
		"bad icon":          func(e *addon.MenuEntry) { e.Icon = "<svg>" },
		"another addon":     func(e *addon.MenuEntry) { e.Path = "/a/calendar" },
		"a prefix only":     func(e *addon.MenuEntry) { e.Path = "/a/notesx" },
		"a core page":       func(e *addon.MenuEntry) { e.Path = "/admin" },
		"no leading slash":  func(e *addon.MenuEntry) { e.Path = "a/notes" },
		"another site":      func(e *addon.MenuEntry) { e.Path = "https://example.com/a/notes" },
		"protocol relative": func(e *addon.MenuEntry) { e.Path = "//example.com" },
		"dot dot":           func(e *addon.MenuEntry) { e.Path = "/a/notes/../../admin" },
		"double slash":      func(e *addon.MenuEntry) { e.Path = "/a/notes//x" },
		"trailing slash":    func(e *addon.MenuEntry) { e.Path = "/a/notes/" },
		"query":             func(e *addon.MenuEntry) { e.Path = "/a/notes?x=1" },
		"javascript":        func(e *addon.MenuEntry) { e.Path = "javascript:alert(1)" },
		"uppercase in path": func(e *addon.MenuEntry) { e.Path = "/a/notes/Archive" },
	}
	for name, change := range cases {
		e := good
		change(&e)
		m := manifest()
		m.Menu = []addon.MenuEntry{e}
		if err := addon.Validate(m, nil); !errors.Is(err, addon.ErrInvalidManifest) {
			t.Errorf("%s: got %v, want ErrInvalidManifest", name, err)
		}
	}
	m = manifest()
	m.Menu = []addon.MenuEntry{good, good}
	if err := addon.Validate(m, nil); !errors.Is(err, addon.ErrInvalidManifest) || !strings.Contains(err.Error(), "twice") {
		t.Errorf("an entry listed twice: got %v", err)
	}
}

// A component that serves the server has no page of its own (#78): a menu
// would be used by people while escaping their rule.
func TestValidateRefusesAMenuOnAServerAddon(t *testing.T) {
	m := manifest()
	m.ForServer = true
	if err := addon.Validate(m, nil); err != nil {
		t.Fatalf("ForServer without a menu: %v", err)
	}
	m.Menu = []addon.MenuEntry{{ID: "notes", LabelKey: "addon_notes_menu", Path: "/a/notes", Icon: "notebook-pen"}}
	err := addon.Validate(m, nil)
	if !errors.Is(err, addon.ErrInvalidManifest) || !strings.Contains(err.Error(), "ForServer") {
		t.Errorf("ForServer with a menu: got %v, want an error naming ForServer", err)
	}
	m.ForServer = false
	if err := addon.Validate(m, nil); err != nil {
		t.Errorf("the same menu without ForServer: %v", err)
	}
}
