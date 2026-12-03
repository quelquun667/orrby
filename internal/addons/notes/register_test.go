package notes_test

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/addons/notes"
)

// Notes ships in every build, asleep until an admin adds it.
func TestNotesIsShipped(t *testing.T) {
	n := 0
	for _, a := range all.Addons() {
		if _, ok := a.(*notes.Addon); ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("all.Addons() holds %d Notes addons, want 1", n)
	}
}
