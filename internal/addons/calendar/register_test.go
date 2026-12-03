package calendar_test

import (
	"testing"

	"github.com/quelquun667/orrby/internal/addons/all"
	"github.com/quelquun667/orrby/internal/addons/calendar"
)

// Calendar ships in every build, asleep until an admin adds it.
func TestCalendarIsShipped(t *testing.T) {
	n := 0
	for _, a := range all.Addons() {
		if _, ok := a.(*calendar.Addon); ok {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("all.Addons() holds %d Calendar addons, want 1", n)
	}
}
