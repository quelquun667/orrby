package audit_test

import (
	"slices"
	"testing"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/storagemove"
)

// The journal takes as the "reason" of a storage move the words the move
// itself uses, and no other (#125): the two lists are the same, but for the
// empty word, which means "no reason".
func TestStorageReasonsAreTheMovesOwn(t *testing.T) {
	var moves []string
	for _, r := range storagemove.Reasons {
		if r != "" {
			moves = append(moves, r)
		}
	}
	if !slices.Equal(moves, audit.StorageReasons) {
		t.Errorf("audit.StorageReasons = %v, storagemove.Reasons = %v", audit.StorageReasons, moves)
	}
}
