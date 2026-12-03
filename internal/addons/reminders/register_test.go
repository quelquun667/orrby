package reminders_test

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/addons/reminders"
)

// Reminders ships in every build, asleep until an admin adds it.
func TestRemindersIsShipped(t *testing.T) {
	n := 0
	for _, a := range all.Addons() {
		if _, ok := a.(*reminders.Addon); ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("all.Addons() holds %d Reminders addons, want 1", n)
	}
}
