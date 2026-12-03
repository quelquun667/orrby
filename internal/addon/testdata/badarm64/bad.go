//go:build arm64

// Package badarm64 is a fixture for the import guard test: an addon whose
// import of the blob storage is built only for arm64, one of the published
// architectures. It lives under testdata, so ./... never builds it.
package badarm64

import "github.com/quelquun667/orrby/internal/storage"

// Normalize is here only to use the import.
var Normalize = storage.NormalizePrefix
