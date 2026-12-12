// Package space is the one interface the file routes use to touch the bytes
// of a space, whatever kind it is (PLAN §3.1):
//
//   - a managed space (ManagedSpace) keeps blobs named by a key in a
//     storage.Storage (local or S3); the database is the truth, so renaming
//     or moving touches nothing on disk;
//   - a mounted space (MountedSpace) is an existing folder on the server,
//     with real names and a real tree; the disk is the truth and the nodes
//     table is only an index of it, kept up to date by a Scanner (initial
//     scan, rescans) and a Watcher (fsnotify).
//
// In both kinds the nodes table is what the routes list and what ids point
// to: a node of a mounted space carries its rel_path (path under the root)
// and its file identity (fs_dev, fs_ino, fs_mtime_ns, fs_ctime_ns). The
// routes resolve an id to a node, check access with internal/access, then
// call the Space with a Ref built from the node, and update the node.
//
// Every path that reaches the disk goes through the rules of paths.go:
// CleanRel for paths from the index, ValidName for names from requests, and
// an os.Root held on the mount root, which refuses ".." and symbolic links
// that leave the root at the time of use (issue #33: a check made earlier
// is never trusted).
package space

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/quelquun667/orrby/internal/storage"
)

// Kind is the kind of a space, as stored in spaces.type.
type Kind string

// Kinds.
const (
	KindManaged Kind = "managed"
	KindMounted Kind = "mounted"
)

// Feature is something only some kinds of spaces do (PLAN §3.1 table).
type Feature int

// Features.
const (
	// Versions: older versions of a file are kept (v0.3). Managed only.
	Versions Feature = iota
	// TimeMachine: the space can be shown as it was at a past date. Managed only.
	TimeMachine
	// S3: the bytes can live in an S3 bucket. Managed only.
	S3
	// ReadOnlyOption: the space can be marked read-only. Mounted only.
	ReadOnlyOption
)

// Errors. The API maps them to answers; each says which.
var (
	// ErrNotFound: nothing at that ref (404 not_found). In a mounted space,
	// the index is then out of date and the caller asks for a rescan of the
	// folder.
	ErrNotFound = errors.New("space: not found")
	// ErrExists: the name is taken in the folder (422 name: taken).
	ErrExists = errors.New("space: name already taken")
	// ErrReadOnly: the space is marked read-only (403 forbidden).
	ErrReadOnly = errors.New("space: read-only space")
	// ErrReadOnlyFS: the space is writable in Orrby but its file system
	// refused the write (EROFS, EACCES, EPERM): 409 mount_read_only_fs.
	ErrReadOnlyFS = errors.New("space: the file system refused the write")
	// ErrOffline: the mount root is missing, is no longer a directory, or
	// was unmounted (see Offline in scan.go): 503 space_offline.
	ErrOffline = errors.New("space: the folder is not available")
	// ErrUnsupported: the kind of space does not do this (managed spaces
	// are listed from the database; mounted ones have no versions).
	ErrUnsupported = errors.New("space: not supported by this kind of space")
	// ErrNotImplemented marks the stubs of this contract.
	ErrNotImplemented = errors.New("space: not implemented yet")
)

// Ref names an item of a space, built by the caller from its node:
// Key for a managed file (nodes.object_key), Path for a mounted item
// (nodes.rel_path, "" for the root). A managed folder has neither: it
// only exists in the database.
type Ref struct {
	Key  string
	Path string
	Dir  bool
}

// FileID is a file's identity on its file system: the device and the inode
// number. It survives a rename or a move inside the same file system, so the
// scanner uses it to keep a node's id (and its access entries, links and
// history) across renames made outside Orrby. See the body of the phase 3bis contract PR for when
// it lies (inode reuse, network shares).
type FileID struct {
	Dev uint64
	Ino uint64
}

// Entry describes an item as the disk (or the storage) sees it.
type Entry struct {
	Name    string
	Dir     bool
	Size    int64
	ModTime time.Time
	// The fields below are only set in a mounted space.
	ID FileID
	// ChangeTime is the inode change time (ctime): no tool can set it, so a
	// content change that kept the size and the mtime (rsync -t, cp -p,
	// touch -d) still shows.
	ChangeTime time.Time
	// BirthNS is the birth time (statx btime) in nanoseconds since the
	// epoch; 0 when the file system keeps none or it was not read.
	BirthNS int64
}

// WriteOptions says how Write behaves when the name is taken.
type WriteOptions struct {
	// Replace moves the existing file to the trash first (the "Replace"
	// choice of the name conflict dialog). Otherwise Write fails with
	// ErrExists and the caller picks "name (2).ext".
	Replace bool
	// TrashBatch is the trash batch of the replaced file, when Replace.
	TrashBatch string
}

// Space is the content side of a space. Every method is safe for concurrent
// use. ctx cancels long copies.
type Space interface {
	Kind() Kind
	// ReadOnly reports the read-only flag of the space (spaces.read_only),
	// not the file system's: a write on a read-only file system fails with
	// ErrReadOnlyFS.
	ReadOnly() bool
	Supports(f Feature) bool

	// Stat describes one item.
	Stat(ctx context.Context, ref Ref) (Entry, error)
	// List reads a folder from the disk (mounted spaces: the scanner uses
	// it). A managed space answers ErrUnsupported: it is listed from the
	// database.
	List(ctx context.Context, dir Ref) ([]Entry, error)
	// Open opens a file for reading; it seeks, for Range requests.
	Open(ctx context.Context, ref Ref) (storage.Object, error)

	// Write stores everything r yields as the file name in dir and returns
	// its ref. The file appears whole or not at all. A managed space makes a
	// new key; a mounted one writes a hidden temporary file in dir, syncs it
	// and renames it to name without replacing anything.
	Write(ctx context.Context, dir Ref, name string, r io.Reader, opts WriteOptions) (Ref, Entry, error)
	// Mkdir creates a folder. A managed space has nothing to do (zero Ref).
	Mkdir(ctx context.Context, dir Ref, name string) (Ref, error)
	// Rename renames an item in its folder; Move moves it to another folder
	// of the same space, under name. Neither replaces an existing item
	// (ErrExists). A managed space has nothing to do and returns ref.
	Rename(ctx context.Context, ref Ref, name string) (Ref, error)
	Move(ctx context.Context, ref Ref, dir Ref, name string) (Ref, error)
	// Trash moves an item to the trash under batch (nodes.trash_batch) and
	// returns where it now is. A mounted space moves it into its .trash
	// folder (TrashRel); a managed space has nothing to do.
	Trash(ctx context.Context, ref Ref, batch string) (Ref, error)
	// Restore brings a trashed item back to dir under name.
	Restore(ctx context.Context, trashed Ref, dir Ref, name string) (Ref, error)
	// Retrash undoes a Restore whose index change did not commit: it moves
	// the item at ref back to the very place trashed it came from, without
	// replacing anything. A managed space has nothing to do.
	Retrash(ctx context.Context, ref Ref, trashed Ref) error
	// Delete removes an item for good (a folder with what is inside).
	// Deleting what is already gone is not an error.
	Delete(ctx context.Context, ref Ref) error
}

// WrittenRemover is a space that can undo its own Write: DeleteWritten
// removes the file written at ref, described by the Entry Write returned,
// and nothing else. A folder or another file put at that name since is
// left in place (Delete would remove it, with what is inside).
type WrittenRemover interface {
	DeleteWritten(ctx context.Context, ref Ref, written Entry) error
}
