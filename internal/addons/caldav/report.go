package caldav

import (
	"net/http"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

const (
	maxHrefs   = 1000 // D:href of one calendar-multiget
	queryEvery = 256  // candidates of a calendar-query between two looks at the context
)

func (c *call) report() {
	n, err := readXML(c.r.Context(), c.r.Body)
	if err != nil {
		c.fail(err, false)
		return
	}
	if n == nil {
		writeError(c.w, errBadXML)
		return
	}
	if c.t.kind != targetCollection {
		writeError(c.w, errReport)
		return
	}
	switch {
	case n.is(nsCalDAV, "calendar-multiget"):
		c.multiget(n)
	case n.is(nsCalDAV, "calendar-query"):
		c.query(n)
	case n.is(nsDAV, "sync-collection"):
		c.syncCollection(n)
	default:
		writeError(c.w, errReport)
	}
}

// multiget answers each href: its item when it names one of this
// collection, 404 otherwise (another collection, another person's, absent).
func (c *call) multiget(n *node) {
	var hrefs []string
	for _, h := range n.children {
		if h.is(nsDAV, "href") {
			hrefs = append(hrefs, strings.TrimSpace(h.text))
		}
	}
	switch {
	case len(hrefs) > maxHrefs:
		writeError(c.w, errTooManyHrefs)
		return
	case len(hrefs) == 0:
		writeError(c.w, errBadXML)
		return
	}
	sel, derr := parsePropSel(n)
	if derr != nil {
		writeError(c.w, derr)
		return
	}
	if !c.open() {
		return
	}
	var names []string
	asked := map[string]bool{}
	for _, h := range hrefs {
		t, ok := hrefTarget(h)
		if ok && t.kind == targetItem && t.owner == c.t.owner && t.key == c.t.key && !asked[t.name] {
			asked[t.name] = true
			names = append(names, t.name)
		}
	}
	ms := newMultistatus(c.w)
	found := map[string]bool{}
	err := c.src.Get(c.r.Context(), c.who.ID, c.key(), names, sel.wantsData(), func(it addon.SyncItem) error {
		if asked[it.Href] && !found[it.Href] {
			found[it.Href] = true
			c.itemResponse(ms, it, sel)
		}
		return nil
	})
	if err != nil {
		c.fail(err, ms.started)
		return
	}
	answered := map[string]bool{}
	for _, h := range hrefs {
		t, ok := hrefTarget(h)
		if ok && found[t.name] && t.kind == targetItem && t.owner == c.t.owner && t.key == c.t.key || answered[h] {
			continue
		}
		answered[h] = true
		ms.status(h, http.StatusNotFound)
	}
	ms.finish("")
}

// query answers a calendar-query: the source filters by its indexes (the
// time-range, by excess; a UID), and the other prop-filters read each
// candidate's text.
func (c *call) query(n *node) {
	plan, derr := parseFilter(n.child(nsCalDAV, "filter"), c.t.syncKind())
	if derr != nil {
		writeError(c.w, derr)
		return
	}
	sel, derr := parsePropSel(n)
	if derr != nil {
		writeError(c.w, derr)
		return
	}
	ms := newMultistatus(c.w)
	if plan.none {
		ms.finish("")
		return
	}
	if !c.open() {
		return
	}
	ctx := c.r.Context()
	seen := 0
	err := c.src.Query(ctx, c.who.ID, c.key(), plan.q, sel.wantsData() || len(plan.props) > 0, func(it addon.SyncItem) error {
		// With prop-filters, each candidate costs its text: ctx at each.
		if seen++; len(plan.props) > 0 || seen%queryEvery == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if len(plan.props) > 0 {
			res, err := calobj.Parse(ctx, it.Data, string(c.t.syncKind()))
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return nil // a text that is not a resource matches nothing
			}
			if ok, err := plan.matches(ctx, res); !ok {
				return err
			}
		}
		if !sel.wantsData() {
			it.Data = nil
		}
		c.itemResponse(ms, it, sel)
		return nil
	})
	if err != nil {
		c.fail(err, ms.started)
		return
	}
	ms.finish("")
}

// syncCollection answers a sync-collection (RFC 6578): what changed since
// the token, each deletion in 404, then the new token. A token the source
// refuses is 403 valid-sync-token, and the client loads everything again.
func (c *call) syncCollection(n *node) {
	// RFC 6578 asks for Depth: 0, but the caldav Python library sends 1.
	// None, 0 and 1 mean the same here; infinity and the rest stay refused.
	if d := strings.ToLower(strings.TrimSpace(c.r.Header.Get("Depth"))); d != "" && d != "0" && d != "1" {
		writeError(c.w, errBadDepth)
		return
	}
	if lv := n.child(nsDAV, "sync-level"); lv != nil && strings.TrimSpace(lv.text) != "1" {
		writeError(c.w, errSyncLevel)
		return
	}
	token := ""
	if t := n.child(nsDAV, "sync-token"); t != nil {
		token = strings.TrimSpace(t.text)
	}
	sel, derr := parsePropSel(n)
	if derr != nil {
		writeError(c.w, derr)
		return
	}
	if !c.open() {
		return
	}
	ms := newMultistatus(c.w)
	next, err := c.src.Changes(c.r.Context(), c.who.ID, c.key(), token, sel.wantsData(), func(ch addon.SyncChange) error {
		if ch.Gone {
			ms.status(itemHref(c.who.ID, c.t.key, ch.Href), http.StatusNotFound)
			return nil
		}
		ch.Item.Href = ch.Href
		c.itemResponse(ms, ch.Item, sel)
		return nil
	})
	if err != nil {
		c.fail(err, ms.started)
		return
	}
	ms.finish("<D:sync-token>" + esc(next) + "</D:sync-token>")
}
