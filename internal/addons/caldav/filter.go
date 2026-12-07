package caldav

import (
	"context"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addon/ical"
)

// queryPlan is a calendar-query's filter, as Orrby reads it.
type queryPlan struct {
	none  bool            // nothing can match (another component, a component not defined)
	q     addon.SyncQuery // what the source filters by an index
	props []propFilter    // tested on the text of each candidate
}

type propTest int

const (
	propDefined propTest = iota
	propNotDefined
	propText
)

// propFilter is one C:prop-filter of the collection's component.
type propFilter struct {
	name     string // upper case
	test     propTest
	text     string
	caseless bool // i;ascii-casemap
	negate   bool
}

// utcForm is the form of a time-range's bounds (RFC 4791 9.9).
const utcForm = "20060102T150405Z"

// The bounds of a calendar-query's prop-filters: each one reads the text of
// every candidate, so 2,490 of them took 6.7 s of CPU for one item.
// Clients send 0 to 2, and a text-match of a few words.
const (
	maxPropFilters = 16
	maxTextMatch   = 1 << 10
)

// parseFilter reads the C:filter of a calendar-query on a collection of
// kind: a VCALENDAR comp-filter, then at most one comp-filter of a
// component, with at most one time-range and prop-filters of text-match or
// is-not-defined. Anything else is refused, rather than answered wrong.
// Pure.
func parseFilter(f *node, kind addon.SyncKind) (queryPlan, *davError) {
	var plan queryPlan
	if f == nil || len(f.children) != 1 {
		return plan, errInvalidFilter
	}
	cal := f.children[0]
	if name, _ := cal.attr("name"); !cal.is(nsCalDAV, "comp-filter") || !strings.EqualFold(name, "VCALENDAR") {
		return plan, errInvalidFilter
	}
	var inner *node
	for _, c := range cal.children {
		switch {
		case c.is(nsCalDAV, "is-not-defined"):
			plan.none = true
		case c.is(nsCalDAV, "comp-filter") && inner == nil:
			inner = c
		default:
			return plan, errFilter
		}
	}
	if inner == nil || plan.none {
		return plan, nil
	}
	if name, _ := inner.attr("name"); !strings.EqualFold(name, component(kind)) {
		plan.none = true
		return plan, nil
	}
	props := 0
	for _, c := range inner.children {
		switch {
		case c.is(nsCalDAV, "is-not-defined"):
			plan.none = true
		case c.is(nsCalDAV, "time-range") && plan.q.Range == nil:
			r, err := parseRange(c)
			if err != nil {
				return plan, err
			}
			plan.q.Range = r
		case c.is(nsCalDAV, "prop-filter"):
			if props++; props > maxPropFilters {
				return plan, errFilter
			}
			pf, err := parsePropFilter(c)
			if err != nil {
				return plan, err
			}
			// UID by an exact text-match: the index (what the Python
			// library's event_by_uid sends).
			if pf.name == "UID" && pf.test == propText && !pf.caseless && !pf.negate && plan.q.UID == "" && pf.text != "" {
				plan.q.UID = pf.text
				continue
			}
			plan.props = append(plan.props, pf)
		default:
			return plan, errFilter
		}
	}
	return plan, nil
}

func parseRange(n *node) (*addon.SyncRange, *davError) {
	var r addon.SyncRange
	start, hasStart := n.attr("start")
	end, hasEnd := n.attr("end")
	if !hasStart && !hasEnd {
		return nil, errInvalidFilter
	}
	for _, b := range []struct {
		v   string
		has bool
		to  *time.Time
	}{{start, hasStart, &r.Start}, {end, hasEnd, &r.End}} {
		if !b.has {
			continue
		}
		t, err := time.Parse(utcForm, b.v)
		if err != nil {
			return nil, errInvalidFilter
		}
		*b.to = t
	}
	if hasStart && hasEnd && !r.End.After(r.Start) {
		return nil, errInvalidFilter
	}
	return &r, nil
}

func parsePropFilter(n *node) (propFilter, *davError) {
	name, _ := n.attr("name")
	pf := propFilter{name: strings.ToUpper(strings.TrimSpace(name))}
	if pf.name == "" || len(n.children) > 1 {
		return pf, errFilter
	}
	if len(n.children) == 0 {
		return pf, nil // defined
	}
	c := n.children[0]
	switch {
	case c.is(nsCalDAV, "is-not-defined"):
		pf.test = propNotDefined
	case c.is(nsCalDAV, "text-match"):
		pf.test, pf.text = propText, c.text
		switch coll, _ := c.attr("collation"); coll {
		case "", "i;ascii-casemap":
			pf.caseless = true
		case "i;octet":
		default:
			return pf, errCollation
		}
		neg, _ := c.attr("negate-condition")
		pf.negate = neg == "yes"
		if len(pf.text) > maxTextMatch {
			return pf, errFilter
		}
		if pf.caseless {
			pf.text = asciiLower(pf.text) // once, not at each candidate
		}
	default: // time-range, param-filter
		return pf, errFilter
	}
	return pf, nil
}

// matches reports whether a component of res (the main one or an
// occurrence changed) meets every prop-filter; ctx is looked at before each
// component. Pure.
func (p queryPlan) matches(ctx context.Context, res *calobj.Resource) (bool, error) {
	for _, comp := range append([]*ical.Component{res.Master}, res.Overrides...) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		all := true
		for _, f := range p.props {
			if !f.meets(comp) {
				all = false
				break
			}
		}
		if all {
			return true, nil
		}
	}
	return false, nil
}

func (f propFilter) meets(c *ical.Component) bool {
	switch f.test {
	case propDefined:
		return c.Has(f.name)
	case propNotDefined:
		return !c.Has(f.name)
	}
	want := f.text // folded already when caseless (parsePropFilter)
	for _, p := range c.All(f.name) {
		v := p.Text()
		if f.caseless {
			v = asciiLower(v)
		}
		if strings.Contains(v, want) != f.negate {
			return true
		}
	}
	return false
}

// asciiLower folds A to Z only (i;ascii-casemap, RFC 4790). Pure.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}
