package directory

import (
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

// HeldSync is a sync the brake held, as the core keeps it (owner's
// decision, 2026-11-26): only an administrator applies it anyway, by the
// core's route, never the addon.
type HeldSync struct {
	At       time.Time
	Report   addon.SyncReport
	Snapshot addon.Snapshot
	// Kind is the kind of directory of the sync (KindLDAP, KindEntra); an
	// Entra ID one's Snapshot carries its TenantID.
	Kind string
}

// HeldStore keeps the last held sync, in memory: a restart forgets it, and
// the next sync holds again.
type HeldStore struct {
	mu sync.Mutex
	h  *HeldSync
}

// Set keeps h, replacing the one held before; nil forgets it (a sync that
// applied).
func (s *HeldStore) Set(h *HeldSync) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.h = h
}

// Get returns the held sync.
func (s *HeldStore) Get() (HeldSync, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.h == nil {
		return HeldSync{}, false
	}
	return *s.h, true
}

// Take returns and forgets the held sync when it is the one held at at: an
// administrator applies the one they saw, never a newer one. found says
// whether one is held at all.
func (s *HeldStore) Take(at time.Time) (h HeldSync, found, same bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.h == nil {
		return HeldSync{}, false, false
	}
	if !s.h.At.Equal(at) {
		return HeldSync{}, true, false
	}
	h = *s.h
	s.h = nil
	return h, true, true
}

// Restore keeps h again unless a newer sync came meanwhile: a forced apply
// that failed.
func (s *HeldStore) Restore(h HeldSync) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.h == nil {
		s.h = &h
	}
}
