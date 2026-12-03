package reminders

import (
	"time"

	"github.com/quelquun667/orrby/internal/addon/recur"
)

// The rules of a repeating reminder live in internal/addon/recur, shared
// with the Calendar addon; these names keep the ones Reminders always used.

// Repeat is how a reminder comes back once done.
type Repeat = recur.Repeat

// The repeats of a reminder.
const (
	Once    = recur.Once
	Daily   = recur.Daily
	Weekly  = recur.Weekly
	Monthly = recur.Monthly
	Yearly  = recur.Yearly
)

// Civil is a date and a time of day on a wall clock, without a time zone.
type Civil = recur.Civil

// ParseCivil reads a date "2006-01-02" and a time "15:04" (recur.ParseCivil).
func ParseCivil(date, clock string) (Civil, error) { return recur.ParseCivil(date, clock) }

// parseStored reads Civil.String's form back.
func parseStored(s string) (Civil, error) { return recur.ParseStored(s) }

// NextCivil returns the occurrence that follows c (recur.NextCivil).
func NextCivil(c Civil, r Repeat, anchorDay int, anchorMonth time.Month) Civil {
	return recur.NextCivil(c, r, anchorDay, anchorMonth)
}

// Instant is the moment the wall clock of loc reads c (recur.Instant).
func Instant(c Civil, loc *time.Location) time.Time { return recur.Instant(c, loc) }

// NextAfter returns the first occurrence after c to come after now
// (recur.NextAfter).
func NextAfter(c Civil, r Repeat, anchorDay int, anchorMonth time.Month, loc *time.Location, now time.Time) (Civil, bool) {
	return recur.NextAfter(c, r, anchorDay, anchorMonth, loc, now)
}

// loadZone reads an IANA time zone name sent by a browser (recur.LoadZone).
func loadZone(name string) (*time.Location, bool) { return recur.LoadZone(name) }
