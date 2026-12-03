package addon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Version history (issues #201 and #202). The mechanics live in the core
// (internal/history): triggers on nodes record every change of a managed
// space while the history is enabled, and old contents are kept by pointer
// (history_blobs) instead of being copied. The history addon owns the
// switch, the settings screen, the routes and the screens; it reaches the
// core only through Host.History. The core judges every right itself: a
// viewer id is passed to each call that shows or changes something, and
// the addon cannot get around it.
//
// The rule behind every answer: no answer gives the name, the size, the
// number or the existence of an item the viewer could not reach today by
// browsing. A folder's path skips the folders the viewer may not see, an
// item that has gone out of reach since is ItemElsewhere with no name, and
// the room used is shown per space only to who may see the whole space.
//
// Order of the errors, the same for every call, so that an answer never
// tells apart what the viewer may not reach: ErrInvalidRequest (a request
// malformed whatever the data), then ErrNotFound (a node, a space or a
// version the viewer may not reach, a version id of another node, never
// told apart from one that does not exist), then ErrHistoryUnavailable,
// then *BeforeFloorError, then ErrNotThen, then ErrForbidden, then the
// errors of the change itself (ErrInTrash, ErrVersionGone, ErrRestoreBusy,
// ErrPlanChanged, ErrRestoreTooLarge, ErrQuotaExceeded). ErrDiskFull and ErrStopped keep
// their meaning.
//
// The core's History is built on internal/history; a host with no core
// answers addonhost.ErrHistoryNotImplemented.

// Errors returned by History. Implementations wrap them, so callers test
// with errors.Is.
var (
	// ErrInvalidRequest: a request malformed whatever the data (a restore
	// without exactly one of NodeID and SpaceID, a node id that is not a
	// UUID, a space id below 1, a zero date, a limit out of 1 to 10,000,
	// To before From, no ids or more than 1,000, an "as" other than "" and
	// "svg", Expect missing on a restore that is not a dry run). The
	// routes answer 422 validation.
	ErrInvalidRequest = errors.New("addon: invalid request")
	// ErrHistoryUnavailable: the space has no history (a mounted space:
	// Orrby shows its folders as they are on the disk). The routes answer
	// 409 history_unavailable.
	ErrHistoryUnavailable = errors.New("addon: this space has no history")
	// ErrBeforeFloor: the date asked is before the oldest instant the
	// history can rebuild (BeforeFloorError says which). Only Children and
	// Restore answer it; Activity starts after the floor instead (the listing
	// at the floor is the first state, not a change). The routes
	// answer 422 before_floor with the floor.
	ErrBeforeFloor = errors.New("addon: before the start of the history")
	// ErrNotThen: the node asked was not there at that date as the viewer
	// may see it (created after, in the trash, deleted for good before, or
	// out of the viewer's sight then). The routes answer 422 not_then.
	ErrNotThen = errors.New("addon: the item was not there at that date")
	// ErrForbidden: the viewer may see what the call names but not do it
	// (a restore without "edit" on its target or on an item it brings back
	// from elsewhere, a download without "view"). Nothing changed. The
	// routes answer 403 forbidden.
	ErrForbidden = errors.New("addon: not allowed")
	// ErrInTrash: RestoreVersion of a file in the trash; restore it from
	// the trash first. Nothing changed. The routes answer 409 in_trash.
	ErrInTrash = errors.New("addon: the file is in the trash")
	// ErrVersionGone: the content of that version is no longer kept (purged,
	// erased with the file, or missing from storage after a restored
	// backup). Nothing changed. The routes answer 410 version_gone.
	ErrVersionGone = errors.New("addon: the content of this version is no longer kept")
	// ErrPlanChanged: a restore whose Expect is not the fingerprint of the
	// plan it would apply now: the tree changed since the dry run shown in
	// the confirmation. Nothing changed; ask the plan again. The routes
	// answer 409 plan_changed.
	ErrPlanChanged = errors.New("addon: the restore plan changed since it was shown")
	// ErrRestoreTooLarge: a restore would make more than MaxRestoreChanges
	// changes; restoring the subfolders one by one works. Nothing changed.
	// The routes answer 413 restore_too_large.
	ErrRestoreTooLarge = errors.New("addon: the restore changes too many items")
	// ErrRestoreBusy: another restore of the same space is running (an
	// "Undo" is a restore too). Two restores at once, to two dates, would
	// leave a tree of neither date. Nothing changed; try again when it
	// ends. The routes answer 409 restore_busy.
	ErrRestoreBusy = errors.New("addon: another restore of this space is running")
	// ErrQuotaExceeded: a restore, or making an old version the content
	// again, would take the space past its quota. Nothing changed. The
	// routes answer 413 quota_exceeded, as an upload.
	ErrQuotaExceeded = errors.New("addon: the space quota would be exceeded")
)

// MaxRestoreChanges is the most changes one restore may make (one
// transaction holds the write lock while it runs).
const MaxRestoreChanges = 20000

// MaxCountIDs is the most node ids one Counts call takes.
const MaxCountIDs = 1000

// BeforeFloorError is the ErrBeforeFloor of a given space: Floor is the
// oldest instant its history can rebuild.
type BeforeFloorError struct {
	Floor time.Time
}

// Error says what the floor is.
func (e *BeforeFloorError) Error() string {
	return fmt.Sprintf("%s (floor %s)", ErrBeforeFloor, e.Floor.UTC().Format(time.RFC3339))
}

// Is makes errors.Is(err, ErrBeforeFloor) true.
func (e *BeforeFloorError) Is(target error) bool { return target == ErrBeforeFloor }

// QuotaSharePercent is the cap of the old versions of a space that has a
// quota: all of them together take at most this share of the quota, so a
// space never takes more than 1.5 times its quota whatever the number of
// versions (owner's decision, 2026-11-19). The old versions are not counted
// in the quota itself.
const QuotaSharePercent = 50

// Bounds of HistorySettings.UnquotedMaxBytes when it is set: 1 GB to 1 PB.
// It is not checked against the size of the disk (unknown on S3).
const (
	MinUnquotedMaxBytes int64 = 1_000_000_000
	MaxUnquotedMaxBytes int64 = 1_000_000_000_000_000
)

// HistorySettings are the settings of the history, set by the addon's
// Configurable and handed to Enable at each start and settings change.
//
// The core keeps the last settings Enable got in its history_settings table
// (one row: retention_seconds, unquoted_max_bytes; whether it records is
// history_spaces.recording): the purge reads them there, so they hold with
// the addon removed or in error. Erase deletes them.
//
// Two limits apply, the first reached wins (owner's decision, 2026-11-19):
// the age (Retention) and the room. The room is capped per space with a
// quota (QuotaSharePercent of its quota, all its old versions together),
// and by UnquotedMaxBytes for the spaces without a quota, all of them
// together. Past the cap of a space with a quota, its oldest replaced
// contents go first. Past UnquotedMaxBytes, the purge takes from the space
// without a quota that holds the most old versions (in bytes), its oldest
// first, then looks again. Either way the floor of the space moves forward:
// the timeline never has a hole. A quota or a cap lowered applies at the
// next purge run.
type HistorySettings struct {
	// Retention is how long an old content is kept after it was replaced,
	// and how far back the timeline goes: 1 to 365 days, 30 by default.
	Retention time.Duration
	// UnquotedMaxBytes caps the old versions of all the spaces without a
	// quota together, MinUnquotedMaxBytes to MaxUnquotedMaxBytes; 0 means
	// the default: 10% of the size of the disk that holds the files in
	// local storage, 50 GB on S3 (whose size is unknown).
	UnquotedMaxBytes int64
}

// ItemNow says what an item shown at a past date has become since.
type ItemNow string

// What an item has become, from the strongest: an item both moved and
// changed is ItemMoved. Each is judged with today's access, as the viewer
// would find it by browsing now.
const (
	ItemSame    ItemNow = "same"
	ItemContent ItemNow = "content" // same name and place, other content
	ItemRenamed ItemNow = "renamed" // same folder, other name
	ItemMoved   ItemNow = "moved"   // in another folder now (maybe renamed too)
	ItemTrashed ItemNow = "trashed"
	ItemGone    ItemNow = "gone" // deleted for good
	// ItemElsewhere: it still exists but the viewer may not reach it today
	// (moved under a folder they may not see, or its access narrowed). Its
	// name, place and content now are not told.
	ItemElsewhere ItemNow = "elsewhere"
)

// HistoryItem is a file or folder as it was at a past date.
type HistoryItem struct {
	// Node is the item as it was: its parent, name, size and type then.
	// Modified is the date of its content then; Trashed is false (an item
	// in the trash at that date is not shown).
	Node
	// Created is when the item was created (its first history line when
	// the history started after it).
	Created time.Time
	// Now says what it has become; NowName is its name now, set for
	// ItemRenamed and ItemMoved only.
	Now     ItemNow
	NowName string
	// Restorable is false when it cannot be brought back as it was: a file
	// whose content at that date is no longer kept.
	Restorable bool
	// SameContent is true when its content then is its content now and the
	// viewer may reach it now, so the current thumbnail shows it. Always
	// false for ItemElsewhere.
	SameContent bool
	// Thumbnail is the current thumbnail state (none, pending, ready or
	// failed) when SameContent, none otherwise: the screens show the
	// current thumbnail only for the same content.
	Thumbnail string
}

// NodeView is a node as the screens show it: the fields of the core's
// node answers (FileNode in web/src/lib/api/types.ts), judged for the
// viewer of the call. Its JSON is that of a FileNode, so the addon sends
// it as it is.
type NodeView struct {
	Node
	Created time.Time
	// ChildCount is, for a folder, the number of children the viewer may
	// see; not sent for a file.
	ChildCount int64
	// Thumbnail is none, pending, ready or failed.
	Thumbnail string
	// Favorite: the viewer starred the node. LinkedByMe: an object the
	// viewer owns and sees is linked to it.
	Favorite, LinkedByMe bool
}

// MarshalJSON writes v as a FileNode: dates in RFC 3339 UTC to the
// second, parentId null at the root, childCount for folders only.
func (v NodeView) MarshalJSON() ([]byte, error) {
	type fileNode struct {
		ID         string  `json:"id"`
		SpaceID    int64   `json:"spaceId"`
		ParentID   *string `json:"parentId"`
		Name       string  `json:"name"`
		IsDir      bool    `json:"isDir"`
		Size       int64   `json:"size"`
		Mime       string  `json:"mime"`
		CreatedAt  string  `json:"createdAt"`
		ModifiedAt string  `json:"modifiedAt"`
		ChildCount *int64  `json:"childCount,omitempty"`
		Thumbnail  string  `json:"thumbnail"`
		Favorite   bool    `json:"favorite"`
		LinkedByMe bool    `json:"linkedByMe"`
	}
	j := fileNode{
		ID: v.ID, SpaceID: v.SpaceID, Name: v.Name, IsDir: v.IsDir, Size: v.Size, Mime: v.MIME,
		CreatedAt:  v.Created.UTC().Format(time.RFC3339),
		ModifiedAt: v.Modified.UTC().Format(time.RFC3339),
		Thumbnail:  v.Thumbnail, Favorite: v.Favorite, LinkedByMe: v.LinkedByMe,
	}
	if v.ParentID != "" {
		parent := v.ParentID
		j.ParentID = &parent
	}
	if v.IsDir {
		n := v.ChildCount
		j.ChildCount = &n
	}
	return json.Marshal(j)
}

// PathItem is one folder of a path, from the space root down.
type PathItem struct {
	ID   string
	Name string
}

// HistoryFolder is a folder as it was at a past date (Children).
type HistoryFolder struct {
	// At is the date asked, Floor the oldest one the space can rebuild.
	At, Floor time.Time
	// Folder is the folder as it was then (name, parent and dates then;
	// ChildCount the items shown, Thumbnail none), or as it is now when it
	// did not exist yet or was in the trash then (Items is then empty);
	// nil for the space root.
	Folder *NodeView
	// Path is the path of the folder then, from the root down, without the
	// folder itself and without the folders the viewer may not see then.
	Path []PathItem
	// Items are what the viewer may see in it then, folders first, then
	// by name.
	Items []HistoryItem
	// AddedSince are the ids of the folder's current children that the
	// viewer may see and that were not in it then.
	AddedSince []string
}

// FileVersion is one content a file had.
type FileVersion struct {
	// ID names the version for ServeVersion and RestoreVersion. It is
	// opaque: sealed by the core (AES-GCM under a key derived from the
	// server's secret key, with the history line as the secret and the
	// node id as the additional data, the nonce derived from both so that
	// one version keeps one id), so it shows nothing of how many changes
	// the server records, cannot be made up, and names nothing on another
	// node (ErrNotFound there). It survives a restart.
	ID string
	// At is when the file got this content; Until when it lost it, zero
	// for the current version.
	At, Until time.Time
	Size      int64
	// SHA256 is the hex digest, "" while not computed.
	SHA256 string
	// By is who wrote it (from the event log); 0 and "" when unknown.
	By     UserID
	ByName string
	// Current is true for the file's content now. Available is false when
	// the content is no longer kept (shown greyed, not restorable).
	Current, Available bool
}

// VersionList lists the versions of a file, newest first.
type VersionList struct {
	Floor    time.Time
	Versions []FileVersion
}

// ActivityPoint is an instant at which the folder's listing changed.
type ActivityPoint struct {
	// At is exact to the second: rebuilding at At shows the change,
	// rebuilding at At minus one second shows the state before it.
	At time.Time
	// N is the number of items that changed at that instant, among those
	// the viewer may see.
	N int
}

// HistoryActivity lists the instants a folder's listing changed, oldest
// first (Activity).
type HistoryActivity struct {
	Floor   time.Time
	Changes []ActivityPoint
	// More is true when the answer was cut at the limit: ask again from
	// the last At plus one second.
	More bool
}

// RestoreRequest names what to restore and to which date: NodeID (a file
// or a folder), or SpaceID alone for the whole space root.
type RestoreRequest struct {
	NodeID  string
	SpaceID int64
	At      time.Time
	// DryRun computes the plan and changes nothing (the confirmation
	// dialog).
	DryRun bool
	// Expect is the Fingerprint of the plan the dry run gave, required
	// without DryRun: the restore applies only that plan, ErrPlanChanged
	// when the tree changed since.
	Expect string
}

// SkipReason says why a restore left an item as it is.
type SkipReason string

// Skip reasons.
const (
	// SkipContentGone: a file whose content at that date is no longer kept.
	SkipContentGone SkipReason = "content_gone"
	// SkipNoAccess: an item under the target that the viewer may see but
	// not change. A folder added since that holds such an item, or one the
	// viewer may not see, stays too and is listed: it tells that something
	// is under it, as the explorer's trash does (403).
	SkipNoAccess SkipReason = "no_access"
	// SkipHoldsTarget: a folder of then that today holds the target (the
	// target was moved into it): it cannot go back under the target, and
	// stays where it is with what it holds.
	SkipHoldsTarget SkipReason = "holds_target"
	// SkipTooDeep: a folder brought back from elsewhere that, with what it
	// holds today, would go deeper than files.MaxFolderDepth (the
	// explorer's limit): it stays where it is with what it holds.
	SkipTooDeep SkipReason = "too_deep"
	// SkipRightsGone: an item deleted for good that had rights of its own
	// (inheritance cut, or hidden from who has no access): its access
	// entries went with it. It comes back with the inheritance cut, hidden
	// and without entries, so only who reaches it without entries (an
	// administrator in a shared space, the owner of a personal space) gets
	// it back; for anyone else it stays deleted, with what was under it.
	SkipRightsGone SkipReason = "rights_gone"
	// SkipFileType: a file that would come back under a name a file type
	// rule of its space refuses now (created again, out of the trash, or
	// renamed back): it stays as it is, as an upload of it would be
	// refused (#329).
	SkipFileType SkipReason = "file_type_blocked"
)

// SkippedItem is an item a restore left as it is.
type SkippedItem struct {
	ID     string
	Name   string
	Reason SkipReason
}

// RestorePlan counts what a restore changes; each item counts once, under
// the first heading that fits it. Items the viewer may not see are neither
// changed, counted nor listed.
type RestorePlan struct {
	// Restored: taken out of the trash, or created again after a deletion
	// for good (a folder with its old id; a file only if its content is
	// kept).
	Restored int
	// Changed: content set back to the one it had.
	Changed int
	// Moved: renamed or moved back inside the restored folder.
	Moved int
	// Trashed: in the folder now but not then, put in the trash in one
	// batch (one trash date, restored together).
	Trashed int
	// BroughtBack: in the folder then, somewhere else now, moved back.
	BroughtBack int
	Skipped     []SkippedItem
	// Fingerprint names this plan: a digest of every change it makes, to
	// send back as RestoreRequest.Expect. It is opaque and tells nothing
	// the plan does not.
	Fingerprint string
}

// RestoreResult is the answer of Restore: the plan, and the restored node
// as it is now (nil for a dry run or the space root).
//
// A restore makes its changes in short write transactions of at most 500
// changes, the lock given back between two (design decision, 2026-11-19):
// other writers wait well under a second instead of failing. It can be run
// again without harm: restoring to the same date after a cut (an error,
// Orrby stopping) puts back what is left and leaves alone what is already
// as it was.
type RestoreResult struct {
	Plan RestorePlan
	Node *NodeView
	// At is the instant of the first change the restore made (zero for a
	// dry run, or when it made none): restoring UndoNodeID (or the root of
	// UndoSpaceID when UndoNodeID is empty) to At minus one second undoes
	// it ("Undo").
	At time.Time
	// Done is how many changes the restore made. Remaining is how many
	// changes of the plan it did not make: it stopped on an error, or an
	// item changed under it in a way it could not apply (gone, its folder
	// gone, moved out). Remaining above zero is "Restore incomplete: run
	// it again" (a new dry run, then the restore, same date).
	Done, Remaining int
	// UndoNodeID and UndoSpaceID name what "Undo" restores to At minus one
	// second: the target, or, when the restore brought items back from
	// other folders, the folder holding the target and those folders (the
	// space root when UndoNodeID is empty). Set when At is and the viewer
	// may restore that folder; otherwise both are empty (UndoSpaceID 0) and
	// no "Undo" is offered.
	UndoNodeID  string
	UndoSpaceID int64
}

// VersionRestoreResult is the answer of RestoreVersion: the file as it is
// now, and the instant of the change (zero when it changed nothing):
// restoring the file to At minus one second undoes it ("Undo").
type VersionRestoreResult struct {
	Node NodeView
	At   time.Time
}

// SpaceHistoryUsage is the room the old contents of one space take.
type SpaceHistoryUsage struct {
	SpaceID int64
	Bytes   int64
	// Versions and Floor are nil for an administrator looking at another
	// person's personal space: only its bytes are shown, as the used room
	// of an account (User.usedBytes) is.
	Versions *int64
	Floor    *time.Time
	// CapBytes is the cap of the space: QuotaSharePercent of its quota, or
	// 0 for a space without a quota (under UnquotedMaxBytes).
	CapBytes int64
}

// HistoryUsage is the room the old contents take, for the settings and
// the Storage page (shown apart: they are not counted in the quota of the
// space; owner's decision, 2026-11-19).
type HistoryUsage struct {
	// Spaces are the managed spaces whose usage the viewer may see: for an
	// administrator every managed space (others' personal spaces with
	// their bytes only); for anyone else their personal space and the
	// shared spaces where they may reach the root and everything under it.
	Spaces []SpaceHistoryUsage
	// UnquotedBytes is what the spaces without a quota take together, and
	// UnquotedMaxBytes their cap in force (the default resolved). Nil for
	// a viewer who is not an administrator.
	UnquotedBytes    *int64
	UnquotedMaxBytes *int64
}

// HistoryCounts counts old versions: what erasing the history would delete
// (the removal dialog: "1,234 old versions, 8.2 GB"), or what deleting some
// items for good would delete with them (the confirmation of "Delete
// forever" and "Empty trash").
type HistoryCounts struct {
	Versions int64
	Bytes    int64
	// Lines is the number of history lines (the timeline).
	Lines int64
}

// History is the core's version history, reached by the history addon
// through Host.History. Dates are in seconds: anything finer is dropped.
// A date after now is read as now. The errors come in the order written
// at the top of this file.
//
// Every deletion for good erases the old versions of what it deletes,
// whoever makes it: "Delete forever", "Empty trash", the 30-day purge of
// the trash, and the deletion of an account or of a space (owner's
// decision, 2026-11-19). The timeline still shows the name, greyed and not
// restorable, until the retention ends.
type History interface {
	// Enable starts recording, or applies new settings: on the first call
	// (or after Disable) it writes the starting state of every managed
	// space in one transaction and the floor becomes now. Calling it again
	// with the history recording only applies s. The core keeps s (see
	// HistorySettings).
	Enable(ctx context.Context, s HistorySettings) error
	// Disable stops recording. What is kept stays readable and keeps
	// ageing under the last settings.
	//
	// The purge is a core task, not the addon's: every hour, while any
	// history line is left, the core removes what is past the retention,
	// then the oldest replaced contents while a cap is passed, in short
	// transactions, deleting the objects after each commit. It runs with
	// the addon added, removed with its data kept, or in error.
	Disable(ctx context.Context) error

	// Children rebuilds a folder (folderID, "" for the root of spaceID) at
	// the date at, as viewer may see it: viewer must be able to list the
	// folder now (ErrNotFound otherwise), and each item is judged by its
	// folders at that date with today's access entries; what it became
	// (HistoryItem.Now) is judged with today's chain. ErrNotFound for a
	// file, ErrHistoryUnavailable for a mounted space, *BeforeFloorError
	// before the floor.
	Children(ctx context.Context, viewer UserID, spaceID int64, folderID string, at time.Time) (HistoryFolder, error)
	// Versions lists the versions of a file viewer may see (live or in the
	// trash). ErrNotFound for a folder.
	Versions(ctx context.Context, viewer UserID, nodeID string) (VersionList, error)
	// ServeVersion writes the content of one version of a file viewer may
	// see, as GET /nodes/{id}/content (download false) or /download (true)
	// would: the same rights (without "view": ErrNotFound for the content,
	// ErrForbidden for the download, as checkPreview and checkDownload),
	// the same headers (type and inline only for the types a browser shows
	// without running anything, sandbox CSP, nosniff, Content-Disposition
	// with the name the file had then), Range, Last-Modified set to the
	// version's At (conditional requests answered 304), HEAD, and
	// r.URL.Query().Get("as") read as the content route reads it ("svg":
	// an SVG as image/svg+xml, sandboxed, only when its content is one;
	// another value: ErrInvalidRequest; ignored for a download). It
	// returns an error before writing anything, for the addon to answer;
	// once it has written, it returns nil (a failed write is logged). The
	// core serves the bytes itself so that the headers on a person's
	// content live in one place and cannot drift between the two routes.
	// ErrVersionGone when the content is no longer kept.
	ServeVersion(w http.ResponseWriter, r *http.Request, viewer UserID, nodeID, versionID string, download bool) error
	// Activity lists the instants between from and to (zero: the floor and
	// now; a from before the floor is read as the floor, without error)
	// when the listing of the folder (folderID, "" for the root of spaceID)
	// changed for viewer: an item that viewer may see at that instant was
	// created, changed, renamed, moved in or out, trashed, restored or
	// deleted. At most limit points (1 to 10,000). ErrInvalidRequest when
	// to is before from.
	Activity(ctx context.Context, viewer UserID, spaceID int64, folderID string, from, to time.Time, limit int) (HistoryActivity, error)

	// Restore brings a file, a folder or a space root back to its state at
	// r.At, in one transaction recorded in the history itself (so it can
	// be undone by restoring to just before). Rights: ErrForbidden without
	// "edit" on the target (the folder, or the file's folder for a file)
	// or on an item it would bring back from elsewhere; an item under the
	// target that viewer may see but not change is left as it is
	// (SkipNoAccess); an item viewer may not see is neither changed nor
	// told. When the target's name is taken next to it by an item viewer
	// may not see, it gets "name (2)" as with any other taken name, and
	// the plan does not name the other item. ErrNotThen, ErrRestoreBusy,
	// ErrPlanChanged, ErrRestoreTooLarge, ErrQuotaExceeded, *BeforeFloorError,
	// ErrHistoryUnavailable.
	Restore(ctx context.Context, viewer UserID, r RestoreRequest) (RestoreResult, error)
	// RestoreVersion makes an old version the file's content again (the
	// current one becomes an old version) and returns the file as it is
	// now with the instant of the change. Restoring the current version
	// changes nothing. ErrForbidden
	// without "edit" on the file, ErrInTrash for a file in the trash,
	// ErrVersionGone when the content is no longer kept, ErrQuotaExceeded
	// when the old content would take the space past its quota.
	RestoreVersion(ctx context.Context, viewer UserID, nodeID, versionID string) (VersionRestoreResult, error)

	// Usage returns the room the old contents take, as viewer may see it
	// (HistoryUsage says what each viewer gets).
	Usage(ctx context.Context, viewer UserID) (HistoryUsage, error)
	// Counts returns the old versions that deleting nodeIDs for good would
	// erase with them (their own and those of everything inside them), for
	// the confirmation of "Delete forever". Only what viewer may see and
	// change counts (the count is partial when some of it is not theirs to
	// change); unknown or unreachable ids count nothing, and a node of a
	// mounted space counts nothing. ErrInvalidRequest without ids or with
	// more than MaxCountIDs.
	Counts(ctx context.Context, viewer UserID, nodeIDs []string) (HistoryCounts, error)
	// CountTrash is Counts for everything in viewer's trash, across the
	// spaces GET /trash lists: the confirmation of "Empty trash".
	CountTrash(ctx context.Context, viewer UserID) (HistoryCounts, error)
	// CountAll counts everything Erase would delete, for the removal
	// dialog (Manifest.EraseImpact); no viewer: only an administrator
	// reaches that dialog.
	CountAll(ctx context.Context) (HistoryCounts, error)
	// Erase calls Disable first, then deletes every history line and the
	// settings, and queues every content kept only for the history for
	// deletion, by chunks. It is the addon's Manifest.Erase; it works with
	// the addon removed, and running it again (after an error, or on an
	// empty history) does the rest without error.
	Erase(ctx context.Context) error
}
