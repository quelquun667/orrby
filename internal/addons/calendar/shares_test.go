package calendar

import (
	"github.com/quelquun667/orrby/internal/addon"
	"testing"
)

// defaultCal is owner's default calendar, made when missing (q may be the
// transaction a test holds: the databases of the tests have one
// connection).
func defaultCal(t *testing.T, q querier, owner addon.UserID) cal {
	t.Helper()
	c, err := ensureDefault(t.Context(), q, owner)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
