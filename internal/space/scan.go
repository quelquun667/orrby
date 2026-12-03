package space

import (
	"context"
	"time"
)

// State is where a mounted space stands, stored in mounts.state and sent to
// the web as is (MountState in web/src/lib/api/types.ts).
type State string

// States.
//
//	pending       added, first scan not started yet
//	scanning      a scan is running (the first one or a full rescan); what is
//	              already indexed can be browsed
//	ready         indexed; watched and rescanned
//	offline       the root is missing, not a folder, or unmounted: the index
//	              is kept untouched, listings show it, file reads and writes
//	              answer 503 space_offline; the space comes back by itself
//	              at the next rescan that finds it
//	suspect_empty the root is there but empty while the index holds files:
//	              nothing is removed from the index until an admin confirms
//	              (Administration > Storage), see Offline
//	error         the scan failed (Progress.Error); retried at the next rescan
const (
	StatePending      State = "pending"
	StateScanning     State = "scanning"
	StateReady        State = "ready"
	StateOffline      State = "offline"
	StateSuspectEmpty State = "suspect_empty"
	StateError        State = "error"
)

// Progress is a scan's progress, kept in memory while it runs and written to
// mounts at the end (and every ProgressEvery during a long scan, so a restart
// shows where it was). There is no total and no percentage: counting the
// files first would double the time of a scan.
type Progress struct {
	State      State
	StartedAt  time.Time
	FinishedAt time.Time // zero while running
	Files      int64     // files indexed so far
	Dirs       int64
	Bytes      int64
	// Skipped counts what was left out, by reason.
	Skipped map[SkipReason]int64
	// Error is a stable reason when State is error: "denied", "io", "root",
	// "other"; when suspect_empty, "replaced" for a root of another
	// identity (ErrRootReplaced), "" for an emptied one.
	Error string
	// Offline lists the folders below the root left as indexed because the
	// disk mounted there is not (Scanner.unmountedBelow).
	Offline []string
}

// ProgressEvery is how often a running scan saves its progress.
const ProgressEvery = 5 * time.Second

// RescanEvery is the default time between two full rescans, which catch what
// the watcher missed (network shares, a full inotify, changes while Orrby was
// stopped). A rescan only stats: 100 000 files take seconds on an SSD,
// minutes on a disk or a network share.
const RescanEvery = time.Hour

// Index is the index side of a scan: the nodes of one mounted space in the
// database. StoreIndex (index.go) implements it on internal/db/store
// (queries in internal/db/queries/mounts.sql).
type Index interface {
	// Children returns the live indexed items of the folder at dirRel;
	// ErrNotFound when that folder is not indexed.
	Children(ctx context.Context, dirRel string) ([]Indexed, error)
	// Apply writes one folder's differences, in transactions of a few
	// thousand rows: items gone first, then items whose kind changed,
	// items found again under another path (Moved: same FileID, old path
	// gone), changed items, and new items. It is tolerant of an index that
	// changed meanwhile (see StoreIndex.Apply).
	Apply(ctx context.Context, dirRel string, d Diff) error
	// ByFileID finds the live indexed items with an identity, for moves
	// (several for hard links).
	ByFileID(ctx context.Context, id FileID) ([]Indexed, error)
	// Count is the number of live indexed items, for suspect_empty.
	Count(ctx context.Context) (int64, error)
	// Lookup returns the live indexed item at rel; ErrNotFound when none.
	Lookup(ctx context.Context, rel string) (Indexed, error)
}

// Indexed is an item as the index knows it.
type Indexed struct {
	NodeID  string
	RelPath string
	Dir     bool
	Size    int64
	ID      FileID
	MtimeNS int64
	CtimeNS int64
	// BirthNS is the birth time (statx btime); 0 when unknown.
	BirthNS int64
}

// Found is an item read from the disk by a scan; its Entry carries the
// birth time (0 when the file system keeps none).
type Found struct {
	Entry
}

// Diff is what a folder scan found different from the index.
type Diff struct {
	Added   []Found
	Changed []Found // same path; size, mtime, ctime, birth time or identity differ
	// Replaced are items whose kind changed at the same path (a file became
	// a folder): the old node goes, a new one comes, in one transaction.
	Replaced []Replace
	// Gone are removed with their subtrees, each only while it still is
	// the live node at its RelPath (Orrby may have trashed or moved it).
	Gone  []Indexed
	Moved []Move
	// Self is the scanned folder itself, read before its content: its
	// mtime and ctime are recorded (a listing compares them to tell a
	// folder changed on the disk). Nil for the root.
	Self *Entry
}

// SkipOtherSpace: a folder that is the root of another mounted space (a
// bind mount of it inside this one); it is indexed by its own space.
const SkipOtherSpace SkipReason = "other_space"

// Replace is an item whose kind changed at the same path.
type Replace struct {
	Old Indexed
	New Found
}

// Move is an item found at a new path with the identity of an indexed item
// whose path is gone: the node keeps its id, so its access entries, links and
// history follow it.
type Move struct {
	NodeID string
	OldRel string // where the index had it: the move only applies while it still is there
	NewRel string
	Entry  Found
	// Revoke: the identity is only a guess (a folder found by its inode
	// without a birth time), the node's access entries are removed.
	Revoke bool
}

// Same reports whether an item on the disk is the indexed one unchanged:
// same identity, size, mtime and ctime. ctime catches what mtime alone
// misses: a tool that sets the mtime back (rsync -t, cp -p, touch -d) cannot
// set the ctime.
func Same(ix Indexed, e Entry) bool {
	return ix.Dir == e.Dir && ix.ID == e.ID && ix.Size == e.Size &&
		ix.MtimeNS == e.ModTime.UnixNano() && ix.CtimeNS == e.ChangeTime.UnixNano()
}

// Offline decides, from what the root looks like, whether a mounted space is
// unavailable instead of empty. A disk that is not mounted leaves an empty
// folder on the parent file system, and a scan that believed it would empty
// the index (losing access entries and links): never.
//
//	missing or not a folder                      -> offline
//	empty, index not empty, other device         -> offline (unmounted disk)
//	empty, index not empty, same device          -> suspect_empty (ask an admin)
//	otherwise                                    -> not offline
//
// lastRoot is the root's identity at the last scan (zero: never scanned).
func Offline(exists, isDir, empty bool, indexed int64, root, lastRoot FileID) (State, bool) {
	switch {
	case !exists || !isDir:
		return StateOffline, true
	case empty && indexed > 0 && lastRoot != (FileID{}) && root.Dev != lastRoot.Dev:
		return StateOffline, true
	case empty && indexed > 0:
		return StateSuspectEmpty, true
	}
	return "", false
}
