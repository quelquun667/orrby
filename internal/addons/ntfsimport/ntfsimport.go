// Package ntfsimport is the component that imports the rights of a Windows
// share (#308): an administrator sends the JSON file of
// deploy/windows/Export-OrrbyRights.ps1, picks a mounted or team space,
// reads a preview folder by folder, then applies it.
//
// The mapping is pure (package mapping: never above Windows). The SIDs are
// resolved, and the entries applied, by the core's directory layer
// (Host.Directory: ResolveSIDs and ApplyRights, granted to this id only),
// which checks the rights of PUT /nodes/{id}/access, applies in one
// transaction and refuses a stale preview.
package ntfsimport

import (
	"context"
	"io/fs"
	"sync"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the component's id.
const ID = "ntfsimport"

// host is what the component uses of addon.Host.
type host interface {
	Caller(ctx context.Context) (addon.Account, bool)
	Directory() (addon.Directory, error)
}

// Addon is the import of Windows rights. It has no table and no task.
type Addon struct {
	mu   sync.Mutex
	host host
}

// New returns the component, not started.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon  = (*Addon)(nil)
	_ addon.Router = (*Addon)(nil)
)

// Manifest describes the component: the directory capability, of which
// the core grants it ResolveSIDs and ApplyRights only.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_ntfsimport_name",
		DescriptionKey: "addon_ntfsimport_description",
		Version:        "0.1.0",
		Capabilities:   []string{addon.CapDirectory},
		ForServer:      true,
	}
}

// Migrations: none.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the host.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = h
	return nil
}

// Stop forgets the host.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) running() host {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.host
}
