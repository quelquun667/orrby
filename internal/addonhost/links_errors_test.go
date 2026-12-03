package addonhost

import (
	"errors"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
)

// The core's link errors reach an addon as the contract's.
func TestLinkErrors(t *testing.T) {
	if err := notFound("n", api.ErrLinkNotFound); !errors.Is(err, addon.ErrNotFound) {
		t.Errorf("not found = %v", err)
	}
	if err := notFound("n", api.ErrTooManyLinks); !errors.Is(err, addon.ErrTooManyLinks) {
		t.Errorf("too many = %v", err)
	}
	if err := notFound("n", nil); err != nil {
		t.Errorf("nil = %v", err)
	}
}
