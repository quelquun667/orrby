// Package goodaddon is a fixture for the import guard test: a package that
// imports only what an addon may use, which the guard must let through. It
// lives under testdata, so ./... never builds it.
package goodaddon

import (
	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/all"
)

// Uses is here only to use the imports.
var Uses = []any{access.None, addon.IDPattern, addontest.Host{}, all.Addons}
