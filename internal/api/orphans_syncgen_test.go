package api

import "testing"

// TestOlderDatabaseRenewsTheSyncGeneration: a database older than its
// storage at the start (the copy before a migration put back by a roll
// back) gets a new sync generation, once for that marker (#68, C-M1): its
// revisions went back, so a device's ETags and tokens must not pass.
func TestOlderDatabaseRenewsTheSyncGeneration(t *testing.T) {
	t.Parallel()
	e := newSweepEnv(t)
	ctx := t.Context()
	gen := func() string {
		t.Helper()
		v, err := e.srv.sweepSetting(ctx, SyncGenerationSetting)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if err := e.srv.setSweepSetting(ctx, SyncGenerationSetting, "aaaaaaaa"); err != nil {
		t.Fatal(err)
	}
	copyOfSettings := e.settingsRows()
	e.srv.markStorageAtStart(ctx)
	if gen() != "aaaaaaaa" {
		t.Fatal("a start that matches its storage renewed the generation")
	}

	e.putBackSettings(copyOfSettings)
	e.srv.markStorageAtStart(ctx)
	renewed := gen()
	if renewed == "aaaaaaaa" || !ValidSyncGeneration(renewed) {
		t.Fatalf("the copy put back keeps %q", renewed)
	}
	e.srv.markStorageAtStart(ctx)
	if gen() != renewed {
		t.Fatal("a second start renewed it again for the same marker")
	}
}
