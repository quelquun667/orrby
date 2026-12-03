// Package badindirect is a fixture for the import guard test: an addon that
// reaches a core package only through another core package. It lives under
// testdata, so ./... never builds it.
package badindirect

import "github.com/quelquun667/orrby/internal/files"

// Validate is here only to use the import.
var Validate = files.ValidateName
