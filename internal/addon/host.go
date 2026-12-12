package addon

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/quelquun667/orrby/internal/access"
)

// Errors returned by Host and its parts. Implementations wrap them, so
// callers test with errors.Is.
var (
	// ErrNotFound: the node, account, link or secret does not exist, or
	// the person asking may not see it (the two are never told apart).
	ErrNotFound = errors.New("addon: not found")
	// ErrCursorExpired: the change feed was purged past the cursor (changes
	// are kept 7 days); the addon must rescan what it follows.
	ErrCursorExpired = errors.New("addon: change cursor expired")
	// ErrStopped: the addon is stopping or removed; the Host refuses new
	// work.
	ErrStopped = errors.New("addon: stopped")
	// ErrTooManyLinks: Links.Link refused a new link, as the object
	// already has 1000 links to files and folders that still exist.
	ErrTooManyLinks = errors.New("addon: too many links for one object")
	// ErrToolsUnavailable: the Tools service is not there or cannot take
	// the job now (stopped, busy, not configured). The addon tries again
	// later, with a growing delay, and holds nothing against the file.
	ErrToolsUnavailable = errors.New("addon: the Tools service is unavailable")
	// ErrUnreadable: the Tools service read the file and can make nothing
	// of it (not a media file, or a damaged or too large one). Trying again
	// gives the same answer until the file changes.
	ErrUnreadable = errors.New("addon: the file cannot be read as media")
	// ErrDiskFull: the disk that holds the data has less free room than a
	// write needs, once the margin the core keeps free is taken off
	// (Host.RequireRoom). The addon refuses the write with a message that
	// says so; trying again works once room is freed.
	ErrDiskFull = errors.New("addon: not enough free disk space")
	// ErrHasThumbnails: PutThumbnails refused a file that has thumbnails
	// Orrby made itself (an image). Nothing is wrong with the file, and
	// there is nothing to do until its content changes.
	ErrHasThumbnails = errors.New("addon: the file has thumbnails made by Orrby")
)

// UserID is the id of an account (users.id).
type UserID int64

// Account is what an addon may know about an account.
type Account struct {
	ID       UserID
	Username string
	IsAdmin  bool
	// Language is the account's interface language ("en", "fr").
	Language string
	// ByToken: the request was made with an API token (the core's own
	// marker, api.RequestIsTokenOf), set by Caller only. A token never
	// acts as an administrator.
	ByToken bool
	// ReadOnly: the request was made with an API token that may only read
	// (scope "read"), set by Caller only (#68). The core already refuses
	// such a token every method that writes; an addon reads it to say so
	// (CalDAV's current-user-privilege-set).
	ReadOnly bool
	// Session is an opaque handle of the session of the request, set by
	// Caller only: an addon that keeps a connection open after the request
	// (a WebSocket) checks it again with Host.SessionAlive.
	Session string
}

// Node is a read-only view of a file or folder.
type Node struct {
	ID      string // UUID
	SpaceID int64
	// ParentID is empty for an item at the root of its space.
	ParentID string
	Name     string
	IsDir    bool
	Size     int64
	// MIME is the detected type of a file, empty for a folder.
	MIME     string
	Modified time.Time
	// Trashed is true while the node is in the trash.
	Trashed bool
}

// ChangeKind says what happened to a node in the change feed.
type ChangeKind string

// Change kinds, as written by the triggers on nodes (node_changes).
const (
	ChangeCreated  ChangeKind = "created"
	ChangeContent  ChangeKind = "content" // the bytes of a file changed, or the type read from them
	ChangeMoved    ChangeKind = "moved"   // renamed or moved
	ChangeTrashed  ChangeKind = "trashed"
	ChangeRestored ChangeKind = "restored"
	ChangeDeleted  ChangeKind = "deleted" // deleted for good
)

// Change is one entry of the change feed, for managed and mounted spaces
// alike.
type Change struct {
	// Seq orders the feed; it is the cursor to pass back to Changes.
	Seq     int64
	NodeID  string
	SpaceID int64
	Kind    ChangeKind
	At      time.Time
}

// LinkState is the state of the node a link points to, as the viewer may
// know it.
type LinkState string

// Link states. A viewer who may not read the node gets LinkUnavailable,
// with nothing that tells whether it was trashed or deleted.
const (
	LinkLive        LinkState = "live"
	LinkTrashed     LinkState = "trashed"
	LinkGone        LinkState = "gone" // deleted for good; the link stays as a witness
	LinkUnavailable LinkState = "unavailable"
)

// LinkedNode is a node linked to one of the addon's objects.
type LinkedNode struct {
	// LinkID identifies the link (node_links.id).
	LinkID int64
	State  LinkState
	// NodeID, Name and Path are set only when State is live or trashed.
	NodeID string
	Name   string
	Path   string
	IsDir  bool
}

// Links is the addon's door to node_links: links from its objects to files
// and folders. The addon id is implied by the Host.
type Links interface {
	// Link links objectID to nodeID on behalf of by, who must be able to
	// read the node (ErrNotFound otherwise). Linking twice is a no-op.
	Link(ctx context.Context, by UserID, objectID, nodeID string) error
	// Unlink removes the link with that id only if it belongs to the addon
	// and to objectID: a link id that comes from a client is never trusted
	// to name an object of the caller. Any other link is left alone.
	Unlink(ctx context.Context, objectID string, linkID int64) error
	// UnlinkObject removes every link of objectID (the object was deleted).
	UnlinkObject(ctx context.Context, objectID string) error
	// UnlinkObjectIn does the same inside tx, a transaction the addon began
	// on Host.DB: the links go or stay with the object's own row. An addon
	// that deletes an object calls it in the transaction of the delete.
	//
	// An object id must never be given out again once its object is gone
	// (draw it at random, or count up without reusing): a link names its
	// object by that id alone, so a reused id would inherit the links of
	// the object that had it. The core removes the links an account made
	// when it deletes the account, in the same transaction, for the objects
	// that go with it.
	UnlinkObjectIn(ctx context.Context, tx *sql.Tx, objectID string) error
	// OfObject returns the nodes linked to objectID as viewer may see them.
	OfObject(ctx context.Context, viewer UserID, objectID string) ([]LinkedNode, error)
	// OfObjects is OfObject for several objects at once, for a page of a
	// list: one entry per id given (empty when it has no link), without a
	// request per object.
	OfObjects(ctx context.Context, viewer UserID, objectIDs []string) (map[string][]LinkedNode, error)
	// OfNode returns the ids of the addon's objects linked to nodeID, when
	// viewer may read the node; the addon then filters what viewer may
	// see of its own objects.
	OfNode(ctx context.Context, viewer UserID, nodeID string) ([]string, error)
}

// Nodes gives read-only lookups of files and folders.
type Nodes interface {
	// Get returns the node when viewer may list it, ErrNotFound otherwise.
	Get(ctx context.Context, viewer UserID, nodeID string) (Node, error)
	// Path returns the node's path from its space root ("/Projects/a.txt")
	// when viewer may list it, ErrNotFound otherwise.
	Path(ctx context.Context, viewer UserID, nodeID string) (string, error)
	// Stat returns the node with no access check, for background work fed
	// by the change feed. What it returns is never shown to a person
	// without Host.Can.
	Stat(ctx context.Context, nodeID string) (Node, error)
	// Open reads a file's content with no access check, on the same terms
	// as Stat.
	Open(ctx context.Context, nodeID string) (io.ReadSeekCloser, error)
	// Files returns at most limit live files (not folders, not in the
	// trash) whose type starts with mimePrefix ("video/"; "" for any) and
	// whose id comes after after ("" for the first page), ordered by id,
	// with no access check, on the same terms as Stat. It is for an addon
	// that rescans what it follows: on its first start, or when the change
	// feed answers ErrCursorExpired.
	Files(ctx context.Context, mimePrefix, after string, limit int) ([]Node, error)
}

// Media is what a probe of a video or sound file says.
type Media struct {
	// Format is the container ffprobe found ("mov,mp4,m4a,3gp,3g2,mj2").
	Format string
	// Duration is in seconds, 0 when unknown.
	Duration float64
	// Width and Height are those of the first video stream as it is shown
	// (its rotation applied), 0 without a video stream.
	Width, Height int
	// Version names, opaquely, the content the probe read; Poster returns
	// it too, and Thumbnail.Version hands it back to PutThumbnails.
	Version string
}

// Tools runs ffmpeg jobs on files through the Tools service (or the local
// ffmpeg), for an addon whose Manifest says NeedsTools. A job reads the
// current version of the file through a job token, with no access check:
// it is background work fed by the change feed, and what it learns is never
// shown to a person without Host.Can. Errors wrap ErrToolsUnavailable (try
// again later), ErrUnreadable (the file is the problem) or ErrNotFound (the
// file is gone or changed meanwhile).
type Tools interface {
	// Available reports whether jobs can run now. The answer is kept a
	// minute (ten seconds after a failure): calling it often costs nothing.
	Available(ctx context.Context) bool
	// Probe reads the file's container, duration and picture size.
	Probe(ctx context.Context, nodeID string) (Media, error)
	// Poster returns one JPEG frame of the video at the position at, in
	// seconds, at most width pixels wide (never enlarged), and the version
	// of the content it read (as Media.Version).
	Poster(ctx context.Context, nodeID string, at float64, width int) (jpeg []byte, version string, err error)
}

// Secret holds a secret value. It prints, logs and marshals as
// "[redacted]"; Reveal returns the value.
type Secret struct{ p *string }

const redacted = "[redacted]"

// NewSecret wraps a value.
func NewSecret(s string) Secret { return Secret{p: &s} }

// Reveal returns the value ("" for the zero Secret).
func (s Secret) Reveal() string {
	if s.p == nil {
		return ""
	}
	return *s.p
}

// String returns "[redacted]".
func (s Secret) String() string { return redacted }

// GoString returns "[redacted]".
func (s Secret) GoString() string { return redacted }

// Format writes "[redacted]" for every verb.
func (s Secret) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, redacted) }

// LogValue returns "[redacted]" to slog.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON returns "[redacted]" as a JSON string.
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText returns "[redacted]".
func (s Secret) MarshalText() ([]byte, error) { return []byte(redacted), nil }

// Secrets stores the addon's secrets, encrypted with /data/secret.key under
// addon.<id>.<field> (see SecretName). They are never returned by the API.
type Secrets interface {
	// Get returns the secret field, ErrNotFound when it is not set.
	Get(ctx context.Context, field string) (Secret, error)
	// Put sets the secret field.
	Put(ctx context.Context, field string, value Secret) error
	// Delete removes the secret field; deleting a missing field is a no-op.
	Delete(ctx context.Context, field string) error
}

// Thumbnail is one encoded thumbnail of a file.
type Thumbnail struct {
	// Size is the longest side in pixels (256 or 1024).
	Size int
	// MIME is "image/webp", "image/jpeg" or "image/png".
	MIME string
	Data []byte
	// Version, when set, is the version of the content the thumbnail was
	// made of (Media.Version, or the one Poster returned): PutThumbnails
	// refuses it with ErrNotFound once the file's content is another one
	// (changed, or moved in a mounted space, after the job read it).
	Version string
}

// Host is the addon's only door to the core. The core gives each started
// addon its own Host, bound to its id; it stays valid until Stop returns
// and then answers ErrStopped.
type Host interface {
	// ID returns the addon's id.
	ID() string

	// DB returns orrby.db for the addon's own tables (a_<id>_*), through
	// its own sqlc code. Core tables are reached only through the Host.
	DB() *sql.DB

	// Caller returns the signed-in account of a request served by the
	// addon's Router (from the request context).
	Caller(ctx context.Context) (Account, bool)
	// Account looks an account up, ErrNotFound when it does not exist.
	Account(ctx context.Context, id UserID) (Account, error)
	// SessionAlive reports whether session (Account.Session of a Caller)
	// still names a live session of the enabled account id: false once it
	// expired or was ended (a logout, a password change, an administrator
	// ending it), once the account is disabled or deleted, and for a new
	// account that took the id of a deleted one. Also false once the
	// account may no longer use this component (#78).
	SessionAlive(ctx context.Context, id UserID, session string) (bool, error)
	// SameOrigin reports whether a request served by the Router comes from
	// Orrby's own pages, by the core's rule for the changes: its Origin on
	// ORRBY_BASE_URL when set, otherwise on the request's host (the
	// forwarded one only from ORRBY_TRUSTED_PROXIES). The core checks the
	// Origin of every POST, PUT, PATCH and DELETE itself; an addon calls it
	// for a GET that must not come from another site, such as a WebSocket
	// upgrade. No Origin is false.
	SameOrigin(r *http.Request) bool

	// APIFor is a transport to the core's own HTTP API (#279), bound to r,
	// the request the addon serves, for an addon that turns a protocol into
	// API calls (WebDAV). It is granted only to an addon whose Manifest
	// declares CapAPILoopback and whose id the core allows it to (only
	// "webdav"); any other addon gets ErrNoLoopback.
	//
	// r must be a request the core let in with an API token sent in Basic
	// on the drive's address, and already checked; any other request
	// (a session cookie, a bearer token, none) gets ErrNoLoopback too. A
	// request sent through the transport is served by the full router in
	// this process, through every check a request from the network goes
	// through, as that token's person and as that client: the core sets
	// the `Authorization` (the token, as a bearer), the client's address,
	// its forwarded headers and its Host from what it recorded when it
	// checked r, never from the request the addon sends nor from r's fields
	// the addon may have changed since. Of the addon's headers only those
	// of the content (Content-Type, Range, If-*, the tus headers) pass;
	// Cookie, Origin, Referer and the others are dropped. Only the files
	// routes are reached (/api/v1/ outside the administration, the
	// account, the sign-in, the setup and the addons); any other path, or
	// a round trip once r has ended, fails with ErrNoLoopback without
	// reaching the API; a round trip still running when r's handler
	// returns is cancelled, whatever its own context. The context of r, its session included, never
	// reaches the API.
	APIFor(r *http.Request) (http.RoundTripper, error)
	// Spool opens a new file in the core's upload folder, on the disk of
	// the data whose room the uploads check, never in os.TempDir: where
	// WebDAV keeps a PUT sent in chunks until its end. It is removed
	// already, and gone with its last handle. Every addon may open one; it
	// bounds what it writes there (an import reads its body from one).
	Spool() (*os.File, error)
	// Directory is the core's identity layer (#303), granted only to an
	// addon whose Manifest declares CapDirectory and whose id the core
	// allows it to (ldap, sso, ntfsimport); any other addon gets
	// ErrNoDirectory.
	Directory() (Directory, error)
	// Shares is the core's table of what a person shares of the addon's
	// objects (1.9.0), granted only to an addon whose Manifest declares
	// CapShares and whose id the core allows it to (SharesAllowed: calendar,
	// reminders); any other addon gets ErrNoShares, a stopped one
	// ErrStopped.
	Shares() (Shares, error)
	// CalendarSync returns the sync sources of the addons that run now, in
	// their registration order (#68): granted only to an addon whose
	// Manifest declares CapCalendarSync and whose id the core allows it to
	// (CalendarSyncAllowed: only "caldav"); empty for any other. Read it
	// again at each request: an addon removed takes its source with it.
	CalendarSync() []SyncSource
	// CalendarSyncFor is CalendarSync for one account: only the sources whose
	// component the account may use (#78). Same capability rule as
	// CalendarSync. Given kinds, only the sources of those kinds, and the
	// rule is read for their components only: a request on one collection
	// costs one reading of a rule, not one per source. Without kinds, every
	// source, each by its own rule.
	CalendarSyncFor(ctx context.Context, owner UserID, kinds ...SyncKind) ([]SyncSource, error)
	// SyncGeneration is the server's sync generation (the core's setting
	// sync.generation): 8 lowercase hexadecimal characters, drawn once and
	// drawn again by each successful restore of a server backup, never at a
	// restart. It enters every ETag and sync token, so that a client
	// synced before a restore loads everything again.
	SyncGeneration(ctx context.Context) (string, error)
	// ValidName reports whether the core accepts name for a file or a
	// folder: the rules of the files API (not empty, not "." nor "..", no
	// "/", no control or hidden format character, no space at either end,
	// at most 255 bytes of UTF-8). WebDAV checks a MOVE's new name with it
	// before it trashes anything, without importing the core.
	ValidName(name string) bool

	// Can reports whether viewer may do action on the node. A node that
	// does not exist is false without error.
	Can(ctx context.Context, viewer UserID, nodeID string, action access.Action) (bool, error)
	// Nodes gives read-only node lookups.
	Nodes() Nodes

	// Changes returns at most limit changes after the cursor after (0 for
	// the start of the feed), oldest first. ErrCursorExpired when changes
	// after the cursor were already purged.
	Changes(ctx context.Context, after int64, limit int) ([]Change, error)
	// LastChange returns the cursor of the newest change, to start
	// following the feed from now.
	LastChange(ctx context.Context) (int64, error)

	// Links gives the addon's links to files and folders.
	Links() Links

	// Secrets gives the addon's secrets.
	Secrets() Secrets

	// Go runs fn in a goroutine owned by the addon, with a context
	// cancelled at Stop. A panic is recovered and counted: too many put
	// the addon in error. name appears in logs.
	Go(name string, fn func(ctx context.Context))
	// Every runs fn first after first, then every interval, until Stop,
	// on the same terms as Go. Runs never overlap.
	Every(name string, first, interval time.Duration, fn func(ctx context.Context))
	// HeavySlot waits for one of the heavy-job slots shared with previews
	// and hashing, and returns the function that gives it back.
	HeavySlot(ctx context.Context) (release func(), err error)

	// Tools runs ffmpeg jobs (video previews); see Tools.
	Tools() Tools

	// Converter runs conversions of files into new files next to them
	// (convert.go), for an addon whose Manifest says NeedsTools.
	Converter() Converter

	// History is the core's version history (history.go), for the history
	// addon only: it records the managed spaces once enabled, and judges
	// the viewer of each call itself.
	History() History

	// Tasks gives the core's task queue (tasks.go): long work a person
	// asked for, shown in the Activity panel.
	Tasks() Tasks

	// Blobs is the addon's own store of objects (blobs.go), in the storage
	// of Orrby, outside the person's files and counted in their quota;
	// erasing the addon deletes them all.
	Blobs() Blobs

	// RequireRoom reports whether the disk that holds the data can take a
	// write of about size more bytes while keeping free the same margin as
	// the uploads (1 GiB): ErrDiskFull when it cannot. Every write of an
	// addon that makes its data grow, from a person's request, calls it
	// first: the core's quota counts files only, so an addon that does not
	// ask lets one account fill the disk. A failure to read the free room
	// is returned as it is. It costs one statfs call.
	RequireRoom(ctx context.Context, size int64) error

	// PutThumbnails stores thumbnails of a live file, marked as made by the
	// addon (erasing the addon removes them), replacing those it made
	// before, and the grid and the viewer show them. A later change of the
	// file's content drops them. ErrNotFound when the file is gone, or its
	// content is not the one of Thumbnail.Version, or changed while they
	// were stored; ErrHasThumbnails for a file Orrby makes
	// thumbnails of itself (an image) is refused.
	PutThumbnails(ctx context.Context, nodeID string, thumbs []Thumbnail) error

	// Logger returns a logger that tags every line with the addon id.
	Logger() *slog.Logger
	// Now returns the current time (a fixed clock in tests).
	Now() time.Time
}
