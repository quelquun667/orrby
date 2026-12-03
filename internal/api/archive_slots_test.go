package api

import (
	"context"
	"errors"
	"testing"
	"time"
)

// One account holds at most maxArchiveListingsPerUser of the listing slots:
// with all four, its own slow listings (a 512 MiB TAR.GZ in a loop) kept
// every core busy and every other account waiting for a 503. A request
// that ends while waiting leaves nothing behind.
func TestArchiveSlotsPerUser(t *testing.T) {
	t.Parallel()
	s := &Server{archiveSlots: make(chan struct{}, maxArchiveListings)}
	try := func(user int64) (func(), error) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		return s.archiveSlot(ctx, user)
	}
	var held []func()
	for range maxArchiveListings {
		release, err := try(1)
		if err != nil {
			if !errors.Is(err, errArchiveBusy) {
				t.Fatal(err)
			}
			break
		}
		held = append(held, release)
	}
	if len(held) != maxArchiveListingsPerUser {
		t.Errorf("one account holds %d slots of %d", len(held), maxArchiveListings)
	}
	release, err := try(2)
	if err != nil {
		t.Fatalf("another account: %v", err)
	}
	release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.archiveSlot(ctx, 1); !errors.Is(err, errArchiveBusy) {
		t.Errorf("a request gone: %v", err)
	}
	for _, release := range held {
		release()
	}
	if len(s.archiveSlots) != 0 || len(s.archiveUsers.slots) != 0 {
		t.Errorf("left behind: %d slots, %d accounts", len(s.archiveSlots), len(s.archiveUsers.slots))
	}
}
