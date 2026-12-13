package addontest

import (
	"errors"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
)

func body(uid string) []byte {
	return []byte("BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nUID:" + uid + "\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
}

// The fake source keeps the rules a caldav test leans on: conditions, UID,
// tokens and traces.
func TestSyncSourceFlow(t *testing.T) {
	ctx := t.Context()
	s := NewSyncSource(addon.SyncEvents)
	const alex addon.UserID = 7
	col, _ := s.Collection(ctx, alex, "events")
	start := col.Token
	if start != "urn:orrby:sync:events:00000000.1:0" {
		t.Fatalf("first token %q", start)
	}
	put, err := s.Put(ctx, alex, "events", addon.SyncPut{Href: "a.ics", Body: body("a"), IfNoneMatch: true})
	if err != nil || !put.Created || put.ETag != `"00000000.1.1"` {
		t.Fatalf("Put = %+v, %v", put, err)
	}
	var se *addon.SyncError
	if _, err := s.Put(ctx, alex, "events", addon.SyncPut{Href: "a.ics", Body: body("a"), IfNoneMatch: true}); !errors.As(err, &se) || se.Status != 412 {
		t.Errorf("If-None-Match on an existing item: %v", err)
	}
	if _, err := s.Put(ctx, alex, "events", addon.SyncPut{Href: "b.ics", Body: body("a")}); !errors.As(err, &se) || se.Href != "a.ics" {
		t.Errorf("a second item with the same UID: %v", err)
	}
	if _, err := s.Put(ctx, alex, "events", addon.SyncPut{Href: "a.ics", Body: body("a"), IfMatch: []string{`"00000000.1.9"`}}); !errors.As(err, &se) || se.Status != 412 {
		t.Errorf("If-Match on another ETag: %v", err)
	}
	s.Seed(alex, "b.ics", "b", body("b"), time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC))
	if err := s.Delete(ctx, alex, "events", "a.ics", []string{"*"}); err != nil {
		t.Fatal(err)
	}
	var changes []addon.SyncChange
	tok, err := s.Changes(ctx, alex, "events", start, false, func(c addon.SyncChange) error { changes = append(changes, c); return nil })
	if err != nil || tok != "urn:orrby:sync:events:00000000.1:3" || len(changes) != 2 ||
		changes[0].Href != "b.ics" || !changes[1].Gone || changes[1].Href != "a.ics" {
		t.Fatalf("Changes = %q, %+v, %v", tok, changes, err)
	}
	var found []string
	q := addon.SyncQuery{Range: &addon.SyncRange{Start: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)}}
	_ = s.Query(ctx, alex, "events", q, false, func(it addon.SyncItem) error { found = append(found, it.Href); return nil })
	if len(found) != 0 {
		t.Errorf("Query after the item's span: %v", found)
	}
	s.SetFloor(alex, 2)
	if _, err := s.Changes(ctx, alex, "events", start, false, func(addon.SyncChange) error { return nil }); !errors.Is(err, addon.ErrSyncTokenInvalid) {
		t.Errorf("a token below the floor: %v", err)
	}
	s.Generation = "0badc0de"
	if _, err := s.Changes(ctx, alex, "events", tok, false, func(addon.SyncChange) error { return nil }); !errors.Is(err, addon.ErrSyncTokenInvalid) {
		t.Errorf("a token of another generation: %v", err)
	}
	if err := s.Delete(ctx, alex, "events", "a.ics", nil); !errors.Is(err, addon.ErrSyncNotFound) {
		t.Errorf("Delete of a gone item: %v", err)
	}
}

// The Host simulates a read-only token and a restore's new generation.
func TestHostReadOnlyAndGeneration(t *testing.T) {
	h := &Host{Accounts: map[addon.UserID]addon.Account{7: {ID: 7, IsAdmin: true}}, CallerID: 7, CallerReadOnly: true}
	if a, ok := h.Caller(t.Context()); !ok || !a.ReadOnly || !a.ByToken || a.IsAdmin {
		t.Errorf("Caller = %+v", a)
	}
	if g, _ := h.SyncGeneration(t.Context()); g != "00000000" {
		t.Errorf("default generation %q", g)
	}
	h.SetGeneration("0badc0de")
	if g, _ := h.SyncGeneration(t.Context()); g != "0badc0de" {
		t.Errorf("generation after a restore %q", g)
	}
}
