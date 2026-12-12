package addonhost

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// shareCore is a core that answers Host.Shares, recording the addon id
// each call names.
type shareCore struct {
	fakeCore
	ids []string
}

func (c *shareCore) note(id string) { c.ids = append(c.ids, id) }

func (c *shareCore) ShareSet(_ context.Context, _ *sql.Tx, addonID string, _, _ int64, _ string, _ []addonshare.Entry) ([]addon.ShareView, error) {
	c.note(addonID)
	return nil, nil
}
func (c *shareCore) ShareOf(_ context.Context, addonID, _ string) ([]addon.ShareView, error) {
	c.note(addonID)
	return []addon.ShareView{{Name: "sam"}}, nil
}
func (c *shareCore) ShareReach(context.Context, int64, int64, []addonshare.Entry) (int, error) {
	return 3, nil
}
func (c *shareCore) SharedWith(_ context.Context, addonID string, _ int64) ([]addon.SharedObject, error) {
	c.note(addonID)
	return nil, nil
}
func (c *shareCore) ShareLevelOf(_ context.Context, addonID string, _, _ int64, _ string) (addonshare.Level, error) {
	c.note(addonID)
	return addonshare.Edit, nil
}
func (c *shareCore) ShareLevelsOf(_ context.Context, addonID string, _ int64, objects map[string]int64) (map[string]addonshare.Level, error) {
	c.note(addonID)
	out := map[string]addonshare.Level{}
	for id, owner := range objects {
		out[id] = addonshare.Level(owner)
	}
	return out, nil
}
func (c *shareCore) ShareForgetIn(_ context.Context, _ *sql.Tx, addonID string, _ int64, _ string) error {
	c.note(addonID)
	return nil
}

var _ ShareCore = (*shareCore)(nil)

// Host.Shares goes to calendar and reminders declaring CapShares, bound to
// their id; caldav and notes get ErrNoShares; an addon outside the list
// that declares it is left out; once stopped, ErrStopped.
func TestHostShares(t *testing.T) {
	database := testDB(t)
	markAdded(t, database, "calendar", "reminders", "caldav", "notes", "probe")
	cal := &loopSpy{fake: &fake{id: "calendar"}, caps: []string{addon.CapShares}}
	rem := &loopSpy{fake: &fake{id: "reminders"}, caps: []string{addon.CapShares}}
	dav := &loopSpy{fake: &fake{id: "caldav"}}
	notes := &loopSpy{fake: &fake{id: "notes"}}
	probe := &loopSpy{fake: &fake{id: "probe"}, caps: []string{addon.CapShares}}
	reg, _ := newRegistry(t, database, cal, rem, dav, notes, probe)
	core := &shareCore{}
	if err := reg.Boot(t.Context(), core); err != nil {
		t.Fatal(err)
	}
	if probe.host.Load() != nil || reg.byID["probe"] != nil {
		t.Error("an addon outside the list that asks for shares was started")
	}
	ctx := t.Context()
	for _, s := range []*loopSpy{dav, notes} {
		if _, err := (*s.host.Load()).Shares(); !errors.Is(err, addon.ErrNoShares) {
			t.Errorf("%s: Shares() = %v, want ErrNoShares", s.id, err)
		}
	}
	for _, s := range []*loopSpy{cal, rem} {
		sh, err := (*s.host.Load()).Shares()
		if err != nil {
			t.Fatalf("%s: Shares() = %v", s.id, err)
		}
		core.ids = nil
		if v, err := sh.Of(ctx, "1"); err != nil || len(v) != 1 {
			t.Errorf("%s Of: %v, %v", s.id, v, err)
		}
		if l, err := sh.LevelOf(ctx, 2, 1, "1"); err != nil || l != addonshare.Edit {
			t.Errorf("%s LevelOf: %v, %v", s.id, l, err)
		}
		if got, err := sh.LevelsOf(ctx, 2, map[string]addon.UserID{"a": 2, "b": 3}); err != nil ||
			got["a"] != addonshare.Edit || got["b"] != addonshare.Owner {
			t.Errorf("%s LevelsOf: %v, %v", s.id, got, err)
		}
		_, _ = sh.SharedWith(ctx, 2)
		_, _ = sh.Set(ctx, nil, 1, 1, "1", nil)
		_ = sh.ForgetIn(ctx, nil, 1, "1")
		for _, id := range core.ids {
			if id != s.id {
				t.Errorf("%s reached the core as %s", s.id, id)
			}
		}
		if len(core.ids) != 6 {
			t.Errorf("%s: %d calls reached the core, want 6", s.id, len(core.ids))
		}
	}
	held, err := (*cal.host.Load()).Shares()
	if err != nil {
		t.Fatal(err)
	}
	reg.Stop()
	if _, err := (*cal.host.Load()).Shares(); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("Shares() once stopped = %v, want ErrStopped", err)
	}
	if _, err := held.Of(ctx, "1"); !errors.Is(err, addon.ErrStopped) {
		t.Errorf("Of on a Shares kept past the stop = %v, want ErrStopped", err)
	}
}
