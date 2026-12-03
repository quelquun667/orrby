// Package baddb is a fixture for the import guard test: an addon that opens
// the core database itself. It lives under testdata, so ./... never builds it.
package baddb

import "github.com/quelquun667/orrby/internal/db"

// Open is here only to use the import.
var Open = db.Open
