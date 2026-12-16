package directory

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/db/store"
)

// rowCounts is the number of rows of each table a sync may write.
func rowCounts(t *testing.T, conn *sql.DB) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range []string{"users", "groups", "group_members", "directory_conflicts", "settings",
		"audit_log", "directory_sync_changes", "spaces"} {
		var n int
		if err := conn.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

func samePreview(t *testing.T, held, applied addon.SyncReport) {
	t.Helper()
	if !held.Held || applied.Held {
		t.Fatalf("held %+v, applied %+v", held, applied)
	}
	if held.Created != applied.Created || held.Conflicts != applied.Conflicts ||
		held.GroupsCreated != applied.GroupsCreated || held.AdminsGranted != applied.AdminsGranted {
		t.Fatalf("the preview says created %d, conflicts %d, groups %d, admins %d; applying did %d, %d, %d, %d",
			held.Created, held.Conflicts, held.GroupsCreated, held.AdminsGranted,
			applied.Created, applied.Conflicts, applied.GroupsCreated, applied.AdminsGranted)
	}
}

// TestHeldPreviewEntraFirst: the first Entra ID sync, held, says what
// applying it does (an account created, a name already taken "To link", a
// new group, an administrator), writes nothing, and applying it right after
// does exactly that.
func TestHeldPreviewEntraFirst(t *testing.T) {
	ctx := context.Background()
	conn := openDB(t)
	q := store.New(conn)
	if _, err := q.CreateUser(ctx, store.CreateUserParams{Username: "sam", Source: "local",
		PasswordHash: sql.NullString{String: "x", Valid: true}}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	snap := addon.Snapshot{TenantID: testTenant, AdminGroupSet: true, Users: []addon.DirectoryUser{
		{ExternalID: "e-noa", Username: "noa", Admin: true},
		{ExternalID: "e-mia", Username: "mia"},
		{ExternalID: "e-sam", Username: "sam"},
	}, Groups: []addon.DirectoryGroup{{ExternalID: "eg-1", Name: "Orrby", Members: []string{"e-noa", "e-mia", "e-sam"}}}}
	before := rowCounts(t, conn)
	held := applyKindAt(t, conn, KindEntra, snap, now, false)
	if !slices.Equal(held.HeldFor, []string{addon.HoldFirst}) || held.Created != 2 || held.Conflicts != 1 ||
		held.GroupsCreated != 1 || held.AdminsGranted != 1 {
		t.Fatalf("preview: %+v", held)
	}
	if after := rowCounts(t, conn); !maps.Equal(before, after) {
		t.Fatalf("a held sync wrote: %v, then %v", before, after)
	}
	samePreview(t, held, applyKindAt(t, conn, KindEntra, snap, now, true))
}

// TestHeldPreviewLDAP: an LDAP sync held by the brake keeps today's fields
// (would disable, rejected, administrators revoked), now with the true
// counts of what applying it creates, SIDs already carried included, and
// writes nothing.
func TestHeldPreviewLDAP(t *testing.T) {
	conn := openDB(t)
	now := time.Unix(1_800_000_000, 0)
	first := addon.Snapshot{AdminGroupSet: true, Users: []addon.DirectoryUser{
		{ExternalID: "g-old", Username: "old", SID: "S-1-5-21-1"},
		{ExternalID: "g-ana", Username: "ana", Admin: true},
		{ExternalID: "g-bob", Username: "bob"},
	}, Groups: []addon.DirectoryGroup{{ExternalID: "gg-old", Name: "Old", SID: "S-1-5-21-9", Members: []string{"g-ana"}}}}
	if rep := applyTx(t, conn, first, now); rep.Created != 3 || rep.GroupsCreated != 1 {
		t.Fatalf("first sync: %+v", rep)
	}
	// old and its group leave the directory; a newcomer takes old's SID
	// (To link), two new groups share a SID (the second To link), one
	// takes the old group's; ana is no longer an administrator; an id
	// listed twice holds the sync.
	snap := addon.Snapshot{AdminGroupSet: true, Users: []addon.DirectoryUser{
		{ExternalID: "g-ana", Username: "ana"},
		{ExternalID: "g-bob", Username: "bob"},
		{ExternalID: "g-bob", Username: "bob2"},
		{ExternalID: "g-neo", Username: "neo", SID: "S-1-5-21-1"},
		{ExternalID: "g-kim", Username: "kim", Admin: true},
	}, Groups: []addon.DirectoryGroup{
		{ExternalID: "gg-a", Name: "A", SID: "S-1-5-21-7", Members: []string{"g-kim"}},
		{ExternalID: "gg-b", Name: "B", SID: "S-1-5-21-7"},
		{ExternalID: "gg-c", Name: "C", SID: "S-1-5-21-9"},
		{ExternalID: "gg-d", Name: "D"},
	}}
	before := rowCounts(t, conn)
	held := applyTx(t, conn, snap, now.Add(time.Hour))
	if !held.Held || !slices.Contains(held.HeldFor, addon.HoldInvalid) {
		t.Fatalf("not held: %+v", held)
	}
	if held.WouldDisable != 1 || held.Rejected != 1 || held.AdminsRevoked != 1 || held.Disabled != 0 {
		t.Fatalf("today's fields: %+v", held)
	}
	if held.Created != 1 || held.Conflicts != 3 || held.GroupsCreated != 2 || held.AdminsGranted != 1 {
		t.Fatalf("preview: %+v", held)
	}
	if after := rowCounts(t, conn); !maps.Equal(before, after) {
		t.Fatalf("a held sync wrote: %v, then %v", before, after)
	}
	samePreview(t, held, applyForced(t, conn, snap, now.Add(time.Hour)))
}
