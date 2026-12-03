//go:build addontest

// Package badtagged is a fixture for the import guard test: an addon whose
// import of the secrets store is behind the addontest build tag. It lives
// under testdata, so ./... never builds it.
package badtagged

import "github.com/quelquun667/orrby/internal/secrets"

// New is here only to use the import.
var New = secrets.NewValue
