package serverbackup

import (
	"strings"

	"github.com/quelquun667/orrby/internal/storage"
)

// KeyColumn is a column of the database that names an object of the
// storage.
type KeyColumn struct {
	Table  string
	Column string
	// Where narrows the rows, or "".
	Where string
	// Size is the SQL expression of the object's size in bytes, for
	// EstimateOf: a column, or an estimate when the table does not say it.
	Size string
}

// KeyColumns is the inventory of the columns whose objects a backup holds:
// every object the cleanup of orphans keeps (internal/db/queries/blobs.sql,
// ObjectRefs) and that lives in the storage. TestKeyColumnsCoverTheSchema
// fails when a migration adds a column named like a key of an object
// (keyColumnName) that is in neither this list nor notBackedUp.
var KeyColumns = []KeyColumn{
	// The content of every file, in the trash too.
	{Table: "nodes", Column: "object_key", Where: "object_key IS NOT NULL", Size: "size"},
	// Old versions kept for the history.
	{Table: "history_blobs", Column: "object_key", Size: "size"},
	// The objects of the addons (Host.Blobs), e.g. a file sent between
	// devices.
	{Table: "addon_blobs", Column: "object_key", Size: "size"},
	// The first history (v0.1): the cleanup still keeps what it names.
	{Table: "node_events", Column: "object_key", Where: "object_key IS NOT NULL", Size: "size"},
	// Thumbnails of the files of managed spaces: Orrby does not make a
	// thumbnail again when its object is missing (internal/api/previews.go,
	// serveThumbnail answers "unavailable" and the state stays ready), so
	// they are kept. Those of mounted spaces ("mthumbs/") live in the data
	// folder, not in the storage, and are not.
	// The size column is the longest side in pixels: a JPEG of quality 82
	// takes about a quarter of a byte per pixel of a square.
	{Table: "thumbnails", Column: "object_key", Where: "object_key LIKE '" + storage.ThumbPrefix + "%'",
		Size: "size * size / 4"},
}

// notBackedUp lists the key columns whose objects a backup leaves out, and
// why.
var notBackedUp = map[string]string{
	"node_history.object_key":         "a version is readable only while history_blobs or nodes names its object",
	"pending_blob_deletes.object_key": "objects waiting to be deleted",
	"upload_intents.object_key":       "uploads in progress, not in the backup",
	"files_crypt_problems.object_key": "a problem of the encryption pass names an object another table names; the archive holds its plain bytes",
	"files_crypt_keys.object_key":     "the encryption pass's ledger of the keys it handled; each object is named by another table",
	"files_crypt_inflight.object_key": "the versions a pass is promoting; each object is named by another table",
	// A storage move only follows keys that the tables above already name
	// (the copies on the target, then the old storage's after the switch),
	// or that are missing or damaged at the source.
	"storage_move_keys.object_key":     "keys a storage move copied: the objects are backed up through the tables that name them",
	"storage_move_problems.object_key": "objects a storage move found missing or damaged at the source",
}

// keyColumnName reports whether a column's name says it holds the key of an
// object of the storage: the criterion of the guard test.
func keyColumnName(name string) bool {
	n := strings.ToLower(name)
	for _, suffix := range []string{"object_key", "blob_key", "storage_key"} {
		if strings.HasSuffix(n, suffix) {
			return true
		}
	}
	return false
}

// keysQuery lists, once each and sorted, the keys of every object the
// database names (KeyColumns), with the largest size a table gives for it.
func keysQuery() string {
	var parts []string
	for _, c := range KeyColumns {
		part := "SELECT " + c.Column + " AS k, " + c.Size + " AS s FROM " + c.Table
		if c.Where != "" {
			part += " WHERE " + c.Where
		}
		parts = append(parts, part)
	}
	return "SELECT k, max(s) AS s FROM (" + strings.Join(parts, " UNION ALL ") + ") GROUP BY k ORDER BY k"
}
