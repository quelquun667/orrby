package addon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// Manifest describes an addon: who it is, what it needs and what it leaves
// in the database. The core reads it before the addon is added, while it is
// added and after it is removed, so it is plain data plus one counting
// function that works without Start.
type Manifest struct {
	// ID names the addon everywhere: routes (/api/v1/addons/<id>/), tables
	// (a_<id>_*), the goose version table (a_<id>_goose_db_version),
	// secrets (addon.<id>.*) and the addons table. It matches IDPattern and
	// never changes once an addon is released.
	ID string

	// NameKey and DescriptionKey are message keys of the web app (as in
	// web/messages/en.json) for the name and the one-line description shown
	// in Administration > Components.
	NameKey        string
	DescriptionKey string

	// Version is the addon's own version, "MAJOR.MINOR.PATCH".
	Version string

	// Requires lists the ids of the addons that must be added before this
	// one (for example a rights import that needs the directory addon).
	Requires []string

	// RequiresAny lists ids of which at least one must be added and
	// running before this addon starts (#68: caldav needs the Calendar or
	// the Reminders). It follows the rules of Requires: at boot the addon
	// is put in error "requires" when none of them runs; a plan starts
	// first those of the list it adds; removing the last of them that runs
	// warns (Impact's RequiredBy) and then puts this addon in error.
	RequiresAny []string

	// Tables is the exact list of tables the addon's migrations leave in
	// the database, all named a_<id>_*. Erasing the addon drops this list,
	// compared with sqlite_master, in one transaction; it never relies on
	// "down" migrations. Shadow tables of virtual tables are not listed:
	// they are derived from Table.Module (see Manifest.Owns).
	Tables []Table

	// Idle says what the addon costs while added and nobody uses it.
	Idle IdleCost

	// NeedsTools is true when the addon only works with the Tools service
	// (ffmpeg). Without it the addon can be added but waits for Tools.
	NeedsTools bool

	// Capabilities lists what the addon asks of the core beyond the common
	// Host. The only one is CapAPILoopback, which the core grants to a
	// fixed list of addons only (LoopbackAllowed); Validate refuses any
	// other, or that one for another addon.
	Capabilities []string

	// Menu lists the sidebar entries of the addon's own screens, shown while
	// it is added (GET /auth/me). Each opens a page under /a/<id>; an addon
	// without screens of its own (video previews) has none.
	Menu []MenuEntry

	// ForServer marks a component that serves the server rather than people
	// (directory, single sign-on, import of Windows rights): it has no "Who can
	// use it" (#78). False by default, so that a component is under the rule
	// unless it says otherwise. A ForServer component has no Menu (Validate).
	ForServer bool

	// Impact counts what erasing the addon's data would take away, for the
	// removal dialog ("214 notes"). The core adds the count of links
	// itself. It runs on a read-only transaction and must only read the
	// addon's own tables; it is called even when the addon is removed with
	// its data kept, so it never needs Start. Nil means nothing to count.
	Impact func(ctx context.Context, q Querier) ([]Count, error)

	// Erase, when set, deletes the data the addon keeps outside its own
	// tables, through the core: the version history keeps its lines and old
	// contents in core tables, reached by Host.History. Erasing the addon
	// calls it after the database copy and before its tables, links,
	// secrets and row are dropped; an error stops the erase before any of
	// them is dropped, and erasing again calls it again (it must be safe to
	// repeat). It works with the addon removed or in error: the Host it
	// gets is not started, and only its ID, History, Logger and Now may be
	// used. Nil for an addon whose data is all in its tables.
	Erase func(ctx context.Context, h Host) error

	// Removed, when set, runs when an administrator removes the addon, its
	// data kept or erased (Erase then runs after it): after its routes
	// drained and its Stop ran, before its row is marked removed. It never
	// runs at a shutdown of Orrby nor when the addon is put in error: what an
	// addon keeps going while it is added, through Orrby's restarts and its
	// own errors, ends here rather than in Stop. The version history stops
	// its recording here: stopping it in Stop would move the start of the
	// timeline to the next boot. An error stops the removal: the addon is
	// stopped but stays added (the next boot or add starts it again), and
	// removing it again calls Removed again (it must be safe to repeat). It
	// gets the same Host as Erase. Nil for an addon with nothing to end.
	Removed func(ctx context.Context, h Host) error

	// EraseImpact counts, like Impact, what Erase would take away ("1,234
	// old versions"; the history addon asks History.CountAll), on the same
	// terms as Erase. The dialog shows its counts after those of Impact.
	// Nil means nothing to count.
	EraseImpact func(ctx context.Context, h Host) ([]Count, error)
}

// MenuEntry is one sidebar entry of an addon.
type MenuEntry struct {
	// ID is unique within the addon ("notes"), a lowercase name.
	ID string
	// LabelKey is the message key of its label ("addon_notes_menu").
	LabelKey string
	// Path is the page it opens: /a/<addon id>, or a page below it.
	Path string
	// Icon is the name of a Lucide icon the web app knows ("notebook-pen").
	Icon string
}

// Table is one table of an addon.
type Table struct {
	// Name is the table name, a_<id>_ followed by the addon's own name.
	Name string
	// Module is empty for an ordinary table and names the module of a
	// virtual table ("fts5", "fts4" or "rtree"). SQLite creates shadow
	// tables for a virtual table (a_notes_fts_data, a_notes_fts_idx...):
	// they belong to the addon without being listed.
	Module string
}

// IdleCost is what an added addon costs while nobody uses it, shown before
// it is added.
type IdleCost struct {
	// MemoryBytes is the memory held while idle, measured on a release
	// build (0 for an addon that only answers requests).
	MemoryBytes int64
	// Tasks is the number of background tasks started through Host.Every
	// or Host.Go while idle (a reminder alarm, an hourly sync...).
	Tasks int
}

// Count is one line of the removal dialog: a message key of the web app
// (which takes a "count" parameter) and the number to show.
type Count struct {
	Key string
	N   int64
}

// Querier is the part of *sql.DB and *sql.Tx that reads.
type Querier interface {
	// QueryContext runs a query that returns rows.
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	// QueryRowContext runs a query that returns at most one row.
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// IDPattern is the rule for addon ids: a lowercase letter, then 1 to 23
// lowercase letters or digits. No underscore, so a_<id>_ never overlaps
// between two addons.
var IDPattern = regexp.MustCompile(`^[a-z][a-z0-9]{1,23}$`)

var (
	messageKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,127}$`)
	// menuName is a menu entry id or a Lucide icon name ("notebook-pen").
	menuName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)
	// menuPathRest is what may follow /a/<id>/ in a menu path.
	menuPathRest = regexp.MustCompile(`^[a-z0-9][a-z0-9/_-]{0,255}$`)
	version      = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	// tableSuffix is what follows a_<id>_ in a table name.
	tableSuffix = regexp.MustCompile(`^[a-z0-9][a-z0-9_]{0,62}$`)
	secretField = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,32}$`)
)

// shadowSuffixes lists, per virtual table module, the shadow tables SQLite
// may create next to a virtual table named T, as T_<suffix>.
var shadowSuffixes = map[string][]string{
	"fts5":  {"data", "idx", "content", "docsize", "config"},
	"fts4":  {"content", "segments", "segdir", "docsize", "stat"},
	"rtree": {"node", "parent", "rowid"},
}

// ErrInvalidManifest wraps every error returned by Validate.
var ErrInvalidManifest = errors.New("addon: invalid manifest")

// TablePrefix returns the prefix of every table of the addon id: "a_<id>_".
func TablePrefix(id string) string { return "a_" + id + "_" }

// VersionTable returns the name of the goose version table of the addon id.
// It carries the addon's prefix, so erasing it is part of the same drop, but
// an addon may not declare or create a table with this name.
func VersionTable(id string) string { return TablePrefix(id) + "goose_db_version" }

// SecretName returns the name under which the core stores the secret field
// of the addon id ("addon.<id>.<field>"), or an error when the field does
// not match ^[a-z0-9][a-z0-9._-]{0,32}$ (the full name stays within the 64
// characters of the secrets store).
func SecretName(id, field string) (string, error) {
	if !IDPattern.MatchString(id) {
		return "", fmt.Errorf("addon: invalid id %q", id)
	}
	if !secretField.MatchString(field) {
		return "", fmt.Errorf("addon: invalid secret field %q", field)
	}
	return "addon." + id + "." + field, nil
}

// Owns reports whether the table name belongs to the addon: a listed table,
// a shadow table of a listed virtual table, or the goose version table.
// Names compare without case, as SQLite does.
func (m Manifest) Owns(name string) bool {
	name = strings.ToLower(name)
	if name == VersionTable(m.ID) {
		return true
	}
	for _, t := range m.Tables {
		tn := strings.ToLower(t.Name)
		if name == tn {
			return true
		}
		for _, s := range shadowSuffixes[t.Module] {
			if name == tn+"_"+s {
				return true
			}
		}
	}
	return false
}

// CapAPILoopback is the capability of Host.APIFor, the loopback to the
// core's API (#279).
const CapAPILoopback = "api-loopback"

// loopbackAddons are the only addons the core grants the loopback to
// (owner's decision, 2026-11-25): a protocol that turns into the files
// API, nothing else.
var loopbackAddons = map[string]bool{"webdav": true}

// LoopbackAllowed reports whether the core grants Host.APIFor to the addon
// with id id and manifest m: m declares CapAPILoopback and id is in the
// fixed list. Pure.
func LoopbackAllowed(id string, m Manifest) bool {
	return loopbackAddons[id] && m.ID == id && slices.Contains(m.Capabilities, CapAPILoopback)
}

// Validate checks a manifest and the addon's migrations against the rules
// every addon follows:
//
//   - the id matches IDPattern, message keys and the version are well
//     formed, Requires and RequiresAny name other valid ids once each,
//     never one in both;
//   - a ForServer addon has no Menu (#78);
//   - every table is named a_<id>_<name>, once, is not the goose version
//     table and does not collide with a shadow table; virtual tables use a
//     known module;
//   - the migrations (goose SQL files, NNN_name.sql) only create, change or
//     write objects named a_<id>_*, create exactly the listed tables
//     (virtual ones with the listed module), and reference no core table
//     except users(id) with ON DELETE CASCADE.
//
// migrations may be nil for an addon without tables. Every error wraps
// ErrInvalidManifest.
func Validate(m Manifest, migrations fs.FS) error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrInvalidManifest}, args...)...))
	}
	if !IDPattern.MatchString(m.ID) {
		bad("id %q does not match %s", m.ID, IDPattern)
		return errors.Join(errs...) // every other rule depends on the id
	}
	if !messageKey.MatchString(m.NameKey) {
		bad("name key %q is not a message key", m.NameKey)
	}
	if !messageKey.MatchString(m.DescriptionKey) {
		bad("description key %q is not a message key", m.DescriptionKey)
	}
	if !version.MatchString(m.Version) {
		bad("version %q is not MAJOR.MINOR.PATCH", m.Version)
	}
	seen := map[string]bool{}
	for _, r := range m.Requires {
		switch {
		case !IDPattern.MatchString(r):
			bad("required addon %q is not a valid id", r)
		case r == m.ID:
			bad("addon %q requires itself", r)
		case seen[r]:
			bad("required addon %q is listed twice", r)
		}
		seen[r] = true
	}
	seenAny := map[string]bool{}
	for _, r := range m.RequiresAny {
		switch {
		case !IDPattern.MatchString(r):
			bad("required addon %q is not a valid id", r)
		case r == m.ID:
			bad("addon %q requires itself", r)
		case seenAny[r]:
			bad("required addon %q is listed twice", r)
		case seen[r]:
			bad("required addon %q is in both Requires and RequiresAny", r)
		}
		seenAny[r] = true
	}
	for _, c := range m.Capabilities {
		switch {
		case c != CapAPILoopback && c != CapDirectory && c != CapCalendarSync && c != CapShares:
			bad("capability %q is unknown", c)
		case c == CapAPILoopback && !loopbackAddons[m.ID], c == CapDirectory && !directoryAddons[m.ID],
			c == CapCalendarSync && !calendarSyncAddons[m.ID], c == CapShares && !sharesAddons[m.ID]:
			bad("capability %q is not granted to addon %q", c, m.ID)
		}
	}
	if m.Idle.MemoryBytes < 0 || m.Idle.Tasks < 0 {
		bad("idle cost is negative")
	}
	if m.ForServer && len(m.Menu) > 0 {
		// A page of its own is used by people: it would escape their rule.
		bad("addon %q serves the server (ForServer) but has a menu", m.ID)
	}
	menuIDs := map[string]bool{}
	for _, e := range m.Menu {
		switch {
		case !menuName.MatchString(e.ID):
			bad("menu entry id %q is not a lowercase name", e.ID)
		case menuIDs[e.ID]:
			bad("menu entry %q is listed twice", e.ID)
		}
		menuIDs[e.ID] = true
		if !messageKey.MatchString(e.LabelKey) {
			bad("menu entry %q: label key %q is not a message key", e.ID, e.LabelKey)
		}
		if !MenuPathOK(m.ID, e.Path) {
			bad("menu entry %q: path %q is not /a/%s or a page below it", e.ID, e.Path, m.ID)
		}
		if !menuName.MatchString(e.Icon) {
			bad("menu entry %q: icon %q is not a lowercase name", e.ID, e.Icon)
		}
	}

	prefix := TablePrefix(m.ID)
	tables := map[string]Table{}
	for _, t := range m.Tables {
		name := t.Name
		switch {
		case !strings.HasPrefix(name, prefix) || !tableSuffix.MatchString(name[len(prefix):]):
			bad("table %q is not named %s<name> (lowercase letters, digits, underscores)", name, prefix)
			continue
		case name == VersionTable(m.ID):
			bad("table %q is reserved for the goose version table", name)
			continue
		case t.Module != "" && shadowSuffixes[t.Module] == nil:
			bad("virtual table %q uses unknown module %q", name, t.Module)
		}
		if _, dup := tables[name]; dup {
			bad("table %q is listed twice", name)
		}
		tables[name] = t
	}
	for _, t := range m.Tables {
		for _, s := range shadowSuffixes[t.Module] {
			if _, clash := tables[t.Name+"_"+s]; clash {
				bad("table %q collides with a shadow table of %q", t.Name+"_"+s, t.Name)
			}
		}
	}

	if migrations != nil {
		created, err := checkMigrations(m.ID, migrations)
		errs = append(errs, err...)
		if len(err) == 0 {
			for name, module := range created {
				t, listed := tables[name]
				switch {
				case !listed:
					bad("migrations create table %q, which Tables does not list", name)
				case t.Module != module:
					bad("table %q is created with module %q but listed with %q", name, module, t.Module)
				}
			}
			for name := range tables {
				if _, ok := created[name]; !ok {
					bad("table %q is listed but no migration creates it", name)
				}
			}
		}
	} else if len(m.Tables) > 0 {
		bad("tables are listed but there are no migrations")
	}
	return errors.Join(errs...)
}

// MenuPathOK reports whether path is a page of the addon id: /a/<id>, or
// /a/<id>/ followed by lowercase letters, digits, "-", "_" and "/", never
// "..", "//" or a query. The web app opens it as is.
func MenuPathOK(id, path string) bool {
	base := "/a/" + id
	if path == base {
		return true
	}
	rest, ok := strings.CutPrefix(path, base+"/")
	return ok && menuPathRest.MatchString(rest) && !strings.Contains(rest, "//") &&
		!strings.HasSuffix(rest, "/")
}
