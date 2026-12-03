// Package badstorage is a fixture for the import guard test: an addon that
// reaches the blob storage directly. It lives under testdata, so ./... never
// builds it.
package badstorage

import "github.com/quelquun667/orrby/internal/storage"

// Normalize is here only to use the import.
var Normalize = storage.NormalizePrefix
