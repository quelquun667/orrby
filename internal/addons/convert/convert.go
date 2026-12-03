// Package convert is the Convert addon (#229): it turns a picture into a
// JPEG, PNG or WebP (resized if asked), a video into an MP4 (H.264 and
// AAC), a sound into an MP3, as a new file next to the original. Each
// conversion is a task of the core's queue (Host.Tasks), shown in the
// Activity panel, and runs ffmpeg in the Tools container (or the local
// ffmpeg) through Host.Converter: ffmpeg reads the file through a job token
// and writes to a pipe only. The conversions themselves are the modules of
// the actions subpackage.
package convert

import (
	"context"
	"io/fs"
	"sync"

	"github.com/quelquun667/orrby/internal/addon"
)

// ID is the addon's id.
const ID = "convert"

// Kind is the task kind of a conversion.
const Kind = ID + ".file"

// Addon is the Convert addon.
type Addon struct {
	mu   sync.Mutex
	host addon.Host
}

// New returns the addon, asleep until an admin adds it.
func New() *Addon { return &Addon{} }

var (
	_ addon.Addon    = (*Addon)(nil)
	_ addon.Router   = (*Addon)(nil)
	_ addon.TaskKind = (*kind)(nil)
)

// Manifest describes the addon: no table of its own (the tasks are the
// core's, the results are files), and the Tools service.
func (a *Addon) Manifest() addon.Manifest {
	return addon.Manifest{
		ID:             ID,
		NameKey:        "addon_convert_name",
		DescriptionKey: "addon_convert_description",
		Version:        "0.1.0",
		Idle:           addon.IdleCost{MemoryBytes: 256 << 10},
		NeedsTools:     true,
	}
}

// Migrations returns nil: the addon has no table.
func (a *Addon) Migrations() fs.FS { return nil }

// Start keeps the Host and registers the task kind.
func (a *Addon) Start(_ context.Context, h addon.Host) error {
	a.mu.Lock()
	a.host = h
	a.mu.Unlock()
	return h.Tasks().Register(&kind{a: a})
}

// Stop forgets the Host; the core takes the kind off the queue.
func (a *Addon) Stop(context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.host = nil
	return nil
}

func (a *Addon) h() (addon.Host, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.host == nil {
		return nil, addon.ErrStopped
	}
	return a.host, nil
}
