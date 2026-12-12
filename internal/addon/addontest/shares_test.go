package addontest_test

import (
	"context"
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addonshare"
)

func sharesHost() *addontest.Host {
	return &addontest.Host{
		AddonID:       "calendar",
		Accounts:      map[addon.UserID]addon.Account{1: {Username: "alex"}, 2: {Username: "sam"}, 3: {Username: "kim"}, 4: {Username: "root"}},
		GroupNames:    map[int64]string{7: "Compta"},
		Groups:        map[addon.UserID][]int64{2: {7}, 3: {7}},
		Admins:        map[addon.UserID]bool{4: true},
		MissingGroups: map[int64]bool{7: true},
	}
}

// S9, as the real core keeps it: Reach is for an active administrator only.
func TestFakeSharesReachIsForAdministrators(t *testing.T) {
	ctx := context.Background()
	h := sharesHost()
	sh, err := h.Shares()
	if err != nil {
		t.Fatal(err)
	}
	entries := []addonshare.Entry{{Kind: addonshare.KindGroup, ID: 7, Level: addonshare.Read}}
	if n, err := sh.Reach(ctx, 4, 1, entries); err != nil || n != 2 {
		t.Errorf("Reach by an administrator = %d, %v; want 2", n, err)
	}
	if n, err := sh.Reach(ctx, 2, 1, entries); !errors.Is(err, addon.ErrShareNotAdmin) || n != 0 {
		t.Errorf("Reach by a plain account = %d, %v; want ErrShareNotAdmin", n, err)
	}
	h.DisabledAccounts = map[addon.UserID]bool{4: true}
	if _, err := sh.Reach(ctx, 4, 1, entries); !errors.Is(err, addon.ErrShareNotAdmin) {
		t.Errorf("Reach by a disabled administrator: %v; want ErrShareNotAdmin", err)
	}
}

// The fake answers as the core: an unknown account wins over an unknown
// group, and a group missing from the directory is shown as such.
func TestFakeSharesAlignedOnTheCore(t *testing.T) {
	ctx := context.Background()
	h := sharesHost()
	sh, _ := h.Shares()
	_, err := sh.Set(ctx, nil, 1, 1, "c1", []addonshare.Entry{
		{Kind: addonshare.KindGroup, ID: 99, Level: addonshare.Read},
		{Kind: addonshare.KindUser, ID: 98, Level: addonshare.Read},
	})
	var unknown *addon.ShareUnknown
	if !errors.As(err, &unknown) || unknown.Field != "users" {
		t.Errorf("an unknown account and an unknown group: %v; want users", err)
	}
	got, err := sh.Set(ctx, nil, 1, 1, "c1", []addonshare.Entry{{Kind: addonshare.KindGroup, ID: 7, Level: addonshare.Read}})
	if err != nil || len(got) != 1 || !got[0].DirectoryMissing {
		t.Errorf("a missing directory group: %+v, %v; want DirectoryMissing", got, err)
	}
	h.MissingGroups = nil
	if v, _ := sh.Of(ctx, "c1"); len(v) != 1 || v[0].DirectoryMissing {
		t.Errorf("a group back in the directory: %+v", v)
	}
}
