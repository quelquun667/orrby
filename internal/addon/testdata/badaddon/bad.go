// Package badaddon is a fixture for the import guard test: an addon that
// reaches the core store directly, which the guard must refuse. It lives
// under testdata, so ./... never builds it.
package badaddon

import "github.com/quelquun667/orrby/internal/db/store"

// Queries is here only to use the import.
var Queries *store.Queries
