//go:build !cgo

// Package badnocgo is a fixture for the import guard test: an addon whose
// import of the store is built only without cgo, as in the published
// binaries. It lives under testdata, so ./... never builds it.
package badnocgo

import "github.com/quelquun667/orrby/internal/db/store"

// Queries is here only to use the import.
var Queries *store.Queries
