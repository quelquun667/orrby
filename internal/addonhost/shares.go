package addonhost

import (
	"context"
	"database/sql"
	"errors"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
	"github.com/quelquun667/orrby/internal/api"
)

// ShareCore is the part of the core behind Host.Shares (*api.Server): the
// table addon_shares and its journal (1.9.0), the addon's id first.
type ShareCore interface {
	ShareSet(ctx context.Context, tx *sql.Tx, addonID string, by, owner int64, objectID string, entries []addonshare.Entry) ([]addon.ShareView, error)
	ShareOf(ctx context.Context, addonID, objectID string) ([]addon.ShareView, error)
	ShareReach(ctx context.Context, by, owner int64, entries []addonshare.Entry) (int, error)
	SharedWith(ctx context.Context, addonID string, person int64) ([]addon.SharedObject, error)
	ShareLevelOf(ctx context.Context, addonID string, person, owner int64, objectID string) (addonshare.Level, error)
	ShareLevelsOf(ctx context.Context, addonID string, person int64, objects map[string]int64) (map[string]addonshare.Level, error)
	ShareForgetIn(ctx context.Context, tx *sql.Tx, addonID string, by int64, objectID string) error
}

var _ ShareCore = (*api.Server)(nil)

// Shares is the core's table of shares, bound to the addon's id, for an
// addon granted it (addon.SharesAllowed, read from its manifest before it
// started); any other addon gets addon.ErrNoShares, a stopped one
// addon.ErrStopped.
func (h *host) Shares() (addon.Shares, error) {
	if !h.shares {
		return nil, addon.ErrNoShares
	}
	if err := h.live(); err != nil {
		return nil, err
	}
	return shares{h}, nil
}

// shares is the addon.Shares of a Host. Each call checks again that the
// addon still runs.
type shares struct{ h *host }

func (s shares) core() (ShareCore, error) {
	if err := s.h.live(); err != nil {
		return nil, err
	}
	c, ok := s.h.r.core.(ShareCore)
	if !ok {
		return nil, errors.New("addon host: no core for shares")
	}
	return c, nil
}

func (s shares) Set(ctx context.Context, tx *sql.Tx, by, owner addon.UserID, objectID string, entries []addonshare.Entry) ([]addon.ShareView, error) {
	c, err := s.core()
	if err != nil {
		return nil, err
	}
	return c.ShareSet(ctx, tx, s.h.id, int64(by), int64(owner), objectID, entries)
}

func (s shares) Of(ctx context.Context, objectID string) ([]addon.ShareView, error) {
	c, err := s.core()
	if err != nil {
		return nil, err
	}
	return c.ShareOf(ctx, s.h.id, objectID)
}

func (s shares) Reach(ctx context.Context, by, owner addon.UserID, entries []addonshare.Entry) (int, error) {
	c, err := s.core()
	if err != nil {
		return 0, err
	}
	return c.ShareReach(ctx, int64(by), int64(owner), entries)
}

func (s shares) SharedWith(ctx context.Context, person addon.UserID) ([]addon.SharedObject, error) {
	c, err := s.core()
	if err != nil {
		return nil, err
	}
	return c.SharedWith(ctx, s.h.id, int64(person))
}

func (s shares) LevelOf(ctx context.Context, person, owner addon.UserID, objectID string) (addonshare.Level, error) {
	c, err := s.core()
	if err != nil {
		return addonshare.None, err
	}
	return c.ShareLevelOf(ctx, s.h.id, int64(person), int64(owner), objectID)
}

func (s shares) LevelsOf(ctx context.Context, person addon.UserID, objects map[string]addon.UserID) (map[string]addonshare.Level, error) {
	c, err := s.core()
	if err != nil {
		return nil, err
	}
	in := make(map[string]int64, len(objects))
	for id, o := range objects {
		in[id] = int64(o)
	}
	return c.ShareLevelsOf(ctx, s.h.id, int64(person), in)
}

func (s shares) ForgetIn(ctx context.Context, tx *sql.Tx, by addon.UserID, objectID string) error {
	c, err := s.core()
	if err != nil {
		return err
	}
	return c.ShareForgetIn(ctx, tx, s.h.id, int64(by), objectID)
}
