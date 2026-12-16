package directory

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/inflight"
)

// The sync's own path of a demotion (#329, #352): the request the role let
// in ends with ErrAdminWithdrawn; the person's other request goes on but may
// no longer use the role; another account's admin request goes on.
func TestSyncDemotionEndsOnlyWhatTheRoleLetIn(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	us := someUsers(3)
	applyTx(t, conn, addon.Snapshot{Users: us}, now)
	// One role at a time: a sync that grants two at once is held.
	for i := range 2 {
		us[i].Admin = true
		if rep := applyTx(t, conn, addon.Snapshot{Users: us, AdminGroupSet: true}, now.Add(time.Duration(i+1)*time.Minute)); rep.AdminsGranted != 1 {
			t.Fatalf("grant %d: %+v", i, rep)
		}
	}
	var demoted, kept int64
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM users WHERE external_id = ?`, us[0].ExternalID).Scan(&demoted); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(t.Context(), `SELECT id FROM users WHERE external_id = ?`, us[1].ExternalID).Scan(&kept); err != nil {
		t.Fatal(err)
	}

	gate := inflight.New()
	asAdmin, _ := gate.Enter(context.Background(), gate.Ticket(), demoted, []byte("s"))
	if !inflight.UseAdmin(asAdmin) {
		t.Fatal("an administrator's request refused the role")
	}
	other, _ := gate.Enter(context.Background(), gate.Ticket(), demoted, []byte("s"))
	otherAdmin, _ := gate.Enter(context.Background(), gate.Ticket(), kept, []byte("k"))
	inflight.UseAdmin(otherAdmin)

	us[0].Admin = false
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	end := gate.Track(tx)
	if _, err := Apply(context.Background(), gate, tx, KindLDAP, addon.Snapshot{Users: us, AdminGroupSet: true}, now.Add(time.Hour), false); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	end()

	if err := inflight.Cause(asAdmin); !errors.Is(err, inflight.ErrAdminWithdrawn) {
		t.Errorf("the request the role let in: cause %v, want ErrAdminWithdrawn", err)
	}
	if inflight.Ended(other) {
		t.Error("the demoted person's other request ended")
	}
	if inflight.UseAdmin(other) {
		t.Error("the demoted person's other request still used the role")
	}
	if inflight.Ended(otherAdmin) {
		t.Error("another administrator's request ended")
	}
}
