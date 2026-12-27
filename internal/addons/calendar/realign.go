package calendar

import (
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/ical"
	"github.com/quelquun667/orrby/internal/addon/recur"
)

// realign moves, in the text res of a series written in UTC, the
// exceptions Orrby wrote while it read such a series on the clock of the
// collection, as 1.13 did (#135): an EXDATE or a RECURRENCE-ID Orrby wrote
// in the other season names, by an hour, no occurrence of the series as
// RFC 5545 repeats it on UTC's clock. home is the zone 1.13 read the text
// in (the collection's, or X-WR-TIMEZONE). It answers how many values it
// moved, and those it left as written, "NAME:value", for the caller to
// log.
//
// The occurrence of the old reading at the wall clock kOld of its zone H
// is, on the device, the one of the same rank in the series: kOld read with
// the offset H has at the DTSTART, v + (offset of H at v - offset of H at
// the DTSTART). For each UTC value v of an EXDATE or a RECURRENCE-ID:
//  1. v on an occurrence of the series (RFC): never touched;
//  2. v on no occurrence of the old reading either: left;
//  3. the new value on no occurrence of the series, or already named by
//     another EXDATE or RECURRENCE-ID: left;
//  4. else v becomes the new value, in its place.
//
// A TZID, floating or DATE value, a series outside the subset (RDATE,
// EXRULE, a rule recur does not read, in either reading) and a text that
// is no series written in UTC are never touched, and never left. The
// components changed get LAST-MODIFIED and DTSTAMP at now, without a
// higher SEQUENCE; a zero now leaves them (an import, so that a file
// imported twice is written once). The DTSTART of a moved occurrence does
// not move.
func realign(res *calobj.Resource, home *time.Location, now time.Time) (moved int, left []string) {
	m := res.Master
	if m == nil || !startsUTC(m) || !repeatsText(m) {
		return 0, nil
	}
	old, err := deriveEventAs(res, home, true)
	if err != nil || !old.hasRule {
		return 0, nil
	}
	cur, err := deriveEventAs(res, home, false)
	if err != nil || !cur.hasRule {
		return 0, nil
	}
	sp, _ := m.Get("DTSTART")
	sd, err := ical.ParseDateTime(sp)
	if err != nil {
		return 0, nil
	}
	h := old.f.zone()
	_, atStart := instantOf(sd).In(h).Zone()
	oldWalk, newWalk := old.series().rs(), cur.series().rs()

	// named counts the occurrences (on UTC's clock) each EXDATE and
	// RECURRENCE-ID names, in any form.
	z := newZoneReader(res.Cal, m, home)
	named := map[recur.Civil]int{}
	for _, p := range m.All("EXDATE") {
		list, err := ical.ParseDateTimes(p)
		if err != nil {
			continue
		}
		for _, d := range list {
			named[z.key(d, cur.f.times, true)]++
		}
	}
	for _, o := range res.Overrides {
		rp, _ := o.Get("RECURRENCE-ID")
		if d, err := ical.ParseDateTime(rp); err == nil {
			named[z.key(d, cur.f.times, true)]++
		}
	}

	// shift is the value d becomes, and whether it moves.
	shift := func(name string, d ical.DateTime) (ical.DateTime, bool) {
		if d.DateOnly || !d.UTC {
			return d, false
		}
		v := instantOf(d)
		was := wallOf(v)
		if newWalk.IsOccurrence(was) {
			return d, false
		}
		if !oldWalk.IsOccurrence(wallOf(v.In(h))) {
			left = append(left, name+":"+d.Format())
			return d, false
		}
		_, atV := v.In(h).Zone()
		c := v.Add(time.Duration(atV-atStart) * time.Second)
		to := wallOf(c)
		if !newWalk.IsOccurrence(to) || named[to] > 0 {
			left = append(left, name+":"+d.Format())
			return d, false
		}
		named[was]--
		named[to]++
		moved++
		return ical.UTC(c), true
	}

	stamp := ical.UTC(now).Format()
	changed := false
	for i, p := range m.Props {
		if p.Name != "EXDATE" {
			continue
		}
		list, err := ical.ParseDateTimes(p)
		if err != nil {
			continue
		}
		values, hit := make([]string, len(list)), false
		for j, d := range list {
			n, ok := shift("EXDATE", d)
			values[j] = n.Format()
			hit = hit || ok
		}
		if hit {
			setPropAt(m, i, strings.Join(values, ","), nil, nil)
			changed = true
		}
	}
	if changed && !now.IsZero() {
		touch(m, stamp, false)
	}
	for _, o := range res.Overrides {
		i := -1
		for k, p := range o.Props {
			if p.Name == "RECURRENCE-ID" {
				i = k
				break
			}
		}
		if i < 0 {
			continue
		}
		d, err := ical.ParseDateTime(o.Props[i])
		if err != nil {
			continue
		}
		if n, ok := shift("RECURRENCE-ID", d); ok {
			setPropAt(o, i, n.Format(), nil, nil)
			if !now.IsZero() {
				touch(o, stamp, false)
			}
		}
	}
	return moved, left
}

// instantOf is the moment of a UTC value.
func instantOf(d ical.DateTime) time.Time {
	return time.Date(d.Year, d.Month, d.Day, d.Hour, d.Minute, d.Second, 0, time.UTC)
}
