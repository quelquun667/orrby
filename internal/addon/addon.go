// Package addon is the contract between Orrby's core and its addons (called
// "components" in the interface).
//
// Addons are compiled into the binary but asleep until an admin adds them
// (owner's decision, 15/11/2026): an addon that is not added has no table,
// route, task, screen or menu. Adding one runs its migrations and Start;
// removing it calls Stop and keeps or erases its data.
//
// An addon is a package under internal/addons/<id>/, listed by hand in
// internal/addons/all. It talks to the core only through Host: it never
// imports internal/db/store, internal/storage, internal/secrets or
// internal/api, and a test enforces that on every package under
// internal/addons/.
//
// Its tables live in orrby.db, are all named a_<id>_*, are created by its
// own goose migrations (version table a_<id>_goose_db_version) and are
// listed exactly in its Manifest. They may reference users(id) with ON
// DELETE CASCADE, and no other core table: files and folders are reached
// through links (Host.Links).
package addon

import (
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
)

// Addon is what every addon implements. The core calls Manifest at any
// time, Migrations before Start, Start once the addon is added (at boot or
// when an admin adds it), and Stop when it is removed or Orrby stops.
type Addon interface {
	// Manifest describes the addon. It is called before the addon is
	// added and must not depend on Start.
	Manifest() Manifest

	// Migrations returns the addon's goose SQL files at the root of the
	// FS (fs.Sub of an embed.FS), or nil for an addon without tables.
	// They run before Start, in their own version table.
	Migrations() fs.FS

	// Start begins the addon's work with the given Host, which stays valid
	// until Stop returns. It returns quickly: long work goes through
	// Host.Go or Host.Every. An error puts the addon in error and Orrby
	// keeps running.
	Start(ctx context.Context, h Host) error

	// Stop ends the addon's work. The core cancels the contexts of its
	// tasks before calling it and waits for them; Stop releases what
	// Start took and returns before ctx is done.
	Stop(ctx context.Context) error
}

// Router is implemented by an addon that serves an API. The core mounts the
// handler once under /api/v1/addons/<id>/, with that prefix stripped, behind
// a session: the handler is only reached by a signed-in person, whom
// Host.Caller returns. A removed addon answers 404 and an addon in error 503
// without the handler being called. The handler gets an allow-list of the
// request's headers (#297): those of the content, the ranges and the
// conditions, the agent, Accept-*, WebDAV's, tus's, a WebSocket's, Origin
// and X-Forwarded-Host (for Host.SameOrigin), and Authorization on the
// drive's address only. Cookie, Proxy-Authorization, X-Forwarded-For,
// X-Real-Ip, X-Setup-Code and any other never reach it: an addon that
// needs a new header adds it to api.addonHeaders.
type Router interface {
	// Handler returns the addon's API handler; it is called once, after
	// Start.
	Handler() http.Handler
}

// Configurable is implemented by an addon with settings (Administration >
// Components). Settings are JSON without secrets, stored by the core in the
// addons table; secrets go through Host.Secrets.
type Configurable interface {
	// Validate checks settings without side effects. Field errors are
	// returned as *FieldError, joined with errors.Join when there are
	// several.
	Validate(ctx context.Context, settings json.RawMessage) error

	// Test tries the settings for real ("Test the connection") without
	// keeping them.
	Test(ctx context.Context, settings json.RawMessage) error

	// Apply switches the running addon to settings that passed Validate.
	// It is also called after Start with the stored settings.
	Apply(ctx context.Context, settings json.RawMessage) error
}

// GateValidator is implemented, besides Configurable, by an addon whose
// settings may leave out the rule that lets people in when a directory
// that syncs those people is added (a TenantLinker, Entra ID): the sync is
// then the gate (owner's decision, 2026-12-15). The host calls it instead
// of Validate to save settings.
type GateValidator interface {
	// ValidateGated is Validate, told whether such a directory is added.
	ValidateGated(ctx context.Context, settings json.RawMessage, directoryGate bool) error
}

// SettingsNormalizer is implemented, besides Configurable, by an addon that
// can say what its stored settings mean once read into its own type, with
// the defaults applied. The journal of a settings save uses it so that a
// field that was absent and the same field at its default value count as
// the same setting (no line for a change nobody made).
type SettingsNormalizer interface {
	// NormalizeSettings returns settings as a JSON object with every
	// setting present, defaults applied. When settings cannot be read it
	// returns them unchanged. Pure.
	NormalizeSettings(settings json.RawMessage) json.RawMessage
}

// FieldError is a settings error tied to one field, shown next to it.
type FieldError struct {
	// Field is the JSON name of the setting.
	Field string
	// Key is a message key of the web app explaining the problem.
	Key string
}

// Error returns the field and the message key.
func (e *FieldError) Error() string { return "addon setting " + e.Field + ": " + e.Key }

// LinkedObject is how an addon shows one of its objects in the "Linked"
// section of a file or folder.
type LinkedObject struct {
	// Title is the object's title ("Meeting notes").
	Title string
	// Detail is an optional short line ("tomorrow 9:00").
	Detail string
	// Path is the web app route that opens the object ("/a/notes/42");
	// empty, or not a clean path under /a/<id>/, the core uses
	// /a/<id>/<object id>.
	Path string
	// Mine is true when the viewer owns the object (the explorer badge
	// only counts the viewer's own links).
	Mine bool
}

// LinkTarget is implemented by an addon whose objects can be linked to
// files and folders. A link gives no right: a person sees a linked object
// only when they may read the node and the addon says they may see the
// object.
type LinkTarget interface {
	// LinkedObjects returns, among objectIDs, the objects viewer may see,
	// keyed by object id. Objects viewer may not see, or that no longer
	// exist, are left out without error. The core gives it 500 ms.
	LinkedObjects(ctx context.Context, viewer UserID, objectIDs []string) (map[string]LinkedObject, error)
}

// SearchResult is one hit of an addon in the Ctrl+K palette.
type SearchResult struct {
	// ObjectID is the addon's id for the object.
	ObjectID string
	// Title is shown in the palette.
	Title string
	// Snippet is an optional excerpt around the match, as plain text.
	Snippet string
	// Path is the web app route that opens the object ("/a/notes/42").
	Path string
}

// Searcher is implemented by an addon whose objects appear in the search
// palette.
type Searcher interface {
	// Search returns at most limit objects viewer may see that match
	// query, best first.
	Search(ctx context.Context, viewer UserID, query string, limit int) ([]SearchResult, error)
}
