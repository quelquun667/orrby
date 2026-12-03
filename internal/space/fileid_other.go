//go:build !unix

package space

import "os"

// FileIDOf has no file identity to give outside unix: renames made outside
// Orrby then look like a delete and a create.
func FileIDOf(os.FileInfo) (FileID, bool) { return FileID{}, false }
