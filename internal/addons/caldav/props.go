package caldav

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
	"github.com/quelquun667/orrby/internal/addonshare"
)

// pname is a property's name.
type pname struct{ ns, local string }

// The properties served (the contract's table).
var (
	pResourceType  = pname{nsDAV, "resourcetype"}
	pPrincipal     = pname{nsDAV, "current-user-principal"}
	pPrincipalURL  = pname{nsDAV, "principal-URL"}
	pOwner         = pname{nsDAV, "owner"}
	pDisplayName   = pname{nsDAV, "displayname"}
	pHomeSet       = pname{nsCalDAV, "calendar-home-set"}
	pAddressSet    = pname{nsCalDAV, "calendar-user-address-set"}
	pPrivileges    = pname{nsDAV, "current-user-privilege-set"}
	pReportSet     = pname{nsDAV, "supported-report-set"}
	pComponentSet  = pname{nsCalDAV, "supported-calendar-component-set"}
	pDataTypes     = pname{nsCalDAV, "supported-calendar-data"}
	pMaxSize       = pname{nsCalDAV, "max-resource-size"}
	pMinDate       = pname{nsCalDAV, "min-date-time"}
	pMaxDate       = pname{nsCalDAV, "max-date-time"}
	pSyncToken     = pname{nsDAV, "sync-token"}
	pCTag          = pname{nsCS, "getctag"}
	pColour        = pname{nsApple, "calendar-color"}
	pOrder         = pname{nsApple, "calendar-order"}
	pETag          = pname{nsDAV, "getetag"}
	pLastModified  = pname{nsDAV, "getlastmodified"}
	pContentLength = pname{nsDAV, "getcontentlength"}
	pContentType   = pname{nsDAV, "getcontenttype"}
	pCalendarData  = pname{nsCalDAV, "calendar-data"}
)

// liveProps are the properties of a target kind, in the order allprop and
// propname give them; C:calendar-data is never among them. Pure.
func liveProps(k targetKind) []pname {
	switch k {
	case targetRoot:
		return []pname{pResourceType, pPrincipal, pDisplayName, pPrivileges}
	case targetPrincipal:
		return []pname{pResourceType, pPrincipal, pPrincipalURL, pOwner, pDisplayName, pHomeSet, pAddressSet, pPrivileges}
	case targetHome:
		return []pname{pResourceType, pPrincipal, pOwner, pDisplayName, pPrivileges}
	case targetCollection:
		return []pname{pResourceType, pPrincipal, pOwner, pDisplayName, pPrivileges, pReportSet, pComponentSet,
			pDataTypes, pMaxSize, pMinDate, pMaxDate, pSyncToken, pCTag, pColour, pOrder}
	}
	return []pname{pResourceType, pETag, pLastModified, pContentLength, pContentType, pPrivileges}
}

// resource is what the properties of one target are drawn from.
type resource struct {
	t    target
	who  addon.Account
	coll addon.SyncCollection // a collection
	item addon.SyncItem       // an item
	// level is what the person may do with the collection, or with the
	// item's collection (1.9.0).
	level addonshare.Level
}

func href(s string) string { return "<D:href>" + esc(s) + "</D:href>" }

// component is the component a collection holds.
func component(k addon.SyncKind) string {
	if k == addon.SyncReminders {
		return "VTODO"
	}
	return "VEVENT"
}

// defaultName is a collection's name until a device sets one.
func defaultName(k addon.SyncKind, language string) string {
	fr := strings.HasPrefix(language, "fr")
	switch {
	case k == addon.SyncReminders && fr:
		return "Rappels"
	case k == addon.SyncReminders:
		return "Reminders"
	case fr:
		return "Calendrier"
	}
	return "Calendar"
}

// privileges is current-user-privilege-set: read everywhere; on a
// collection and its items, the right to write from Edit up, unless the
// token may only read; write-properties to the owner only (a person a
// collection is shared with still sets their own colour and order). Pure.
func privileges(r resource) string {
	out := "<D:privilege><D:read/></D:privilege>"
	if (r.t.kind != targetCollection && r.t.kind != targetItem) || r.who.ReadOnly || r.level < addonshare.Edit {
		return out
	}
	for _, p := range []string{"write", "write-content", "bind", "unbind"} {
		out += "<D:privilege><D:" + p + "/></D:privilege>"
	}
	if r.level == addonshare.Owner {
		out += "<D:privilege><D:write-properties/></D:privilege>"
	}
	return out
}

// collectionName is a collection's displayname: the name set, or the
// default in the language of the person asking; a shared one says whose it
// is, "Family (sam)". Pure.
func collectionName(r resource) string {
	name := r.coll.Name
	if name == "" {
		name = defaultName(r.t.syncKind(), r.who.Language)
	}
	if r.coll.OwnerName != "" {
		name += " (" + r.coll.OwnerName + ")"
	}
	return name
}

// propValue renders the property p of r, as XML; ok is false when r has no
// such property (answered 404 in its propstat). Pure.
func propValue(r resource, p pname) (string, bool) {
	k := r.t.kind
	me := principalHref(r.who.ID)
	switch p {
	case pResourceType:
		switch k {
		case targetPrincipal:
			return "<D:collection/><D:principal/>", true
		case targetCollection:
			return "<D:collection/><C:calendar/>", true
		case targetItem:
			return "", true
		}
		return "<D:collection/>", true
	case pPrincipal:
		return href(me), k != targetItem
	case pPrincipalURL, pHomeSet, pAddressSet:
		v := me
		if p == pHomeSet {
			v = homeHref(r.who.ID)
		}
		return href(v), k == targetPrincipal
	case pOwner:
		// A shared collection's owner is someone else, whose principal the
		// person may not read: none, rather than a wrong one.
		return href(me), k == targetPrincipal || k == targetHome || k == targetCollection && r.level == addonshare.Owner
	case pDisplayName:
		switch k {
		case targetPrincipal:
			return esc(r.who.Username), true
		case targetCollection:
			return esc(collectionName(r)), true
		case targetItem:
			return "", false
		}
		return "Orrby", true
	case pPrivileges:
		return privileges(r), true
	case pCalendarData:
		return esc(string(r.item.Data)), k == targetItem && r.item.Data != nil
	}
	if k == targetItem {
		return itemValue(r, p)
	}
	if k == targetCollection {
		return collectionValue(r, p)
	}
	return "", false
}

func collectionValue(r resource, p pname) (string, bool) {
	switch p {
	case pReportSet:
		out := ""
		for _, rep := range []string{"C:calendar-multiget", "C:calendar-query", "D:sync-collection"} {
			out += "<D:supported-report><D:report><" + rep + "/></D:report></D:supported-report>"
		}
		return out, true
	case pComponentSet:
		return `<C:comp name="` + component(r.t.syncKind()) + `"/>`, true
	case pDataTypes:
		return `<C:calendar-data content-type="text/calendar" version="2.0"/>`, true
	case pMaxSize:
		return strconv.Itoa(calobj.MaxResource), true
	case pMinDate:
		return "19000101T000000Z", true
	case pMaxDate:
		return "29991231T235959Z", true
	case pSyncToken, pCTag:
		return esc(r.coll.Token), true
	case pColour:
		return esc(r.coll.Colour), r.coll.Colour != ""
	case pOrder:
		return strconv.Itoa(r.coll.Order), r.coll.Order != 0
	}
	return "", false
}

func itemValue(r resource, p pname) (string, bool) {
	switch p {
	case pETag:
		return esc(r.item.ETag), true
	case pLastModified:
		return r.item.Modified.UTC().Format(http.TimeFormat), !r.item.Modified.IsZero()
	case pContentLength:
		return strconv.FormatInt(r.item.Size, 10), true
	case pContentType:
		return "text/calendar; charset=utf-8; component=" + component(r.t.syncKind()), true
	}
	return "", false
}

// propSel is what a PROPFIND or a REPORT asks for.
type propSel struct {
	all   bool    // allprop, or an empty PROPFIND
	names bool    // propname
	props []pname // prop, or allprop's include
}

// wantsData reports whether the texts must be read: C:calendar-data asked
// by its name.
func (s propSel) wantsData() bool { return !s.names && slices.Contains(s.props, pCalendarData) }

// maxProps bounds the properties one D:prop (or D:include) names: each one
// unknown is a 404 in every response, so 5,000 of them made a PROPFIND of
// 10,000 items answer 1.4 GB. Clients ask for 2 to 40.
const maxProps = 200

// parsePropSel reads the D:prop, D:allprop (with D:include) or D:propname
// child of n; none of them is allprop. More than maxProps properties is
// errXMLTooComplex. Pure.
func parsePropSel(n *node) (propSel, *davError) {
	names := func(of *node) []pname {
		var out []pname
		for _, c := range of.children {
			out = append(out, pname{c.name.Space, c.name.Local})
		}
		return out
	}
	var sel propSel
	switch {
	case n.child(nsDAV, "propname") != nil:
		return propSel{names: true}, nil
	case n.child(nsDAV, "prop") != nil:
		sel = propSel{props: names(n.child(nsDAV, "prop"))}
	case n.child(nsDAV, "allprop") != nil && n.child(nsDAV, "include") != nil:
		sel = propSel{all: true, props: names(n.child(nsDAV, "include"))}
	default:
		return propSel{all: true}, nil
	}
	if len(sel.props) > maxProps {
		return propSel{}, errXMLTooComplex
	}
	return sel, nil
}

// propstats answers sel for r: the properties found in 200, the others in
// 404. Pure.
func propstats(r resource, sel propSel) []propstat {
	ok := propstat{status: http.StatusOK}
	missing := propstat{status: http.StatusNotFound}
	seen := map[pname]bool{}
	add := func(p pname, quiet bool) {
		if seen[p] {
			return
		}
		seen[p] = true
		v, found := propValue(r, p)
		switch {
		case found && sel.names:
			ok.props = append(ok.props, propOut{name: p})
		case found:
			ok.props = append(ok.props, propOut{name: p, value: v})
		case !quiet:
			missing.props = append(missing.props, propOut{name: p})
		}
	}
	if sel.all || sel.names {
		for _, p := range liveProps(r.t.kind) {
			add(p, true)
		}
	}
	for _, p := range sel.props {
		add(p, false)
	}
	return []propstat{ok, missing}
}

// propfindDepth reads PROPFIND's Depth: absent is 1, as Sabre takes it
// (some clients leave it out); infinity is refused. Pure.
func propfindDepth(v string) (int, *davError) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "1":
		return 1, nil
	case "0":
		return 0, nil
	case "infinity":
		return 0, errDepthInfinity
	}
	return 0, errBadDepth
}

func (c *call) propfind() {
	depth, derr := propfindDepth(c.r.Header.Get("Depth"))
	if derr != nil {
		writeError(c.w, derr)
		return
	}
	ctx := c.r.Context()
	n, err := readXML(ctx, c.r.Body)
	if err != nil {
		c.fail(err, false)
		return
	}
	sel := propSel{all: true}
	if n != nil {
		if !n.is(nsDAV, "propfind") {
			writeError(c.w, errBadXML)
			return
		}
		var derr *davError
		if sel, derr = parsePropSel(n); derr != nil {
			writeError(c.w, derr)
			return
		}
	}
	if (c.t.kind == targetCollection || c.t.kind == targetItem) && !c.open() {
		return
	}
	base := resource{t: c.t, who: c.who}
	ms := newMultistatus(c.w)
	switch c.t.kind {
	case targetRoot, targetPrincipal:
		ms.response(c.t.href(), propstats(base, sel))
	case targetHome:
		// #78: only the collections whose addon the account may use; all
		// read before the answer starts, so that an error is a clean 500.
		var cols []homeCollection
		if depth == 1 {
			var err error
			if cols, err = c.homeCollections(ctx); err != nil {
				c.fail(err, false)
				return
			}
		}
		ms.response(c.t.href(), propstats(base, sel))
		for _, hc := range cols {
			ms.response(hc.t.href(), propstats(resource{t: hc.t, who: c.who, coll: hc.col, level: hc.col.Level}, sel))
		}
	case targetCollection:
		ms.response(c.t.href(), propstats(resource{t: c.t, who: c.who, coll: c.col, level: c.col.Level}, sel))
		if depth == 1 {
			err = c.src.Items(ctx, c.who.ID, c.key(), sel.wantsData(), func(it addon.SyncItem) error {
				c.itemResponse(ms, it, sel)
				return nil
			})
			if err != nil {
				c.fail(err, ms.started)
				return
			}
		}
	case targetItem:
		found := false
		err := c.src.Get(ctx, c.who.ID, c.key(), []string{c.t.name}, sel.wantsData(), func(it addon.SyncItem) error {
			found = true
			c.itemResponse(ms, it, sel)
			return nil
		})
		if err == nil && !found {
			err = errNotFound
		}
		if err != nil {
			c.fail(err, ms.started)
			return
		}
	}
	ms.finish("")
}

// itemResponse writes one item of the collection of the call.
func (c *call) itemResponse(ms *multistatus, it addon.SyncItem, sel propSel) {
	t := target{kind: targetItem, owner: c.who.ID, key: c.t.key, name: it.Href}
	ms.response(t.href(), propstats(resource{t: t, who: c.who, item: it, level: c.col.Level}, sel))
}

// The collections of the home (1.9.0): a source lists at most
// maxCollections, of which maxOwnCollections of the person's own (hidden
// ones included), then those shared with them; the address keeps to it
// even if a source gave more.
const (
	maxOwnCollections = 50
	maxCollections    = 100
)

// capCollections keeps, in their order, the person's own collections up to
// maxOwnCollections, then the others up to maxCollections in all. Pure.
func capCollections(refs []addon.SyncCollectionRef) []addon.SyncCollectionRef {
	out := make([]addon.SyncCollectionRef, 0, min(len(refs), maxCollections))
	own := 0
	for _, r := range refs {
		if len(out) == maxCollections {
			break
		}
		if r.Level == addonshare.Owner {
			if own == maxOwnCollections {
				continue
			}
			own++
		}
		out = append(out, r)
	}
	return out
}

// homeCollection is one collection of the home, as the person sees it.
type homeCollection struct {
	t   target
	col addon.SyncCollection
}

// homeCollections reads the collections of the home: for each source the
// person may use, in the order of the sources (the Calendar, then the
// Reminders), its collections in the order it gives (one's own, then the
// shared ones). One whose share went away since the list is left out.
func (c *call) homeCollections(ctx context.Context) ([]homeCollection, error) {
	list, err := c.h.CalendarSyncFor(ctx, c.who.ID)
	if err != nil {
		return nil, err
	}
	var out []homeCollection
	for _, src := range list {
		refs, err := src.Collections(ctx, c.who.ID)
		if err != nil {
			return nil, err
		}
		for _, ref := range capCollections(refs) {
			if k, ok := keyKind(ref.Key); !ok || k != src.SyncKind() {
				continue // a key that names no address of this source
			}
			col, err := src.Collection(ctx, c.who.ID, ref.Key)
			switch {
			case errors.Is(err, addon.ErrSyncNotFound):
				continue
			case err != nil:
				return nil, err
			case !oneAddress(ref.Key, col):
				continue
			}
			out = append(out, homeCollection{t: target{kind: targetCollection, owner: c.who.ID, key: ref.Key}, col: col})
		}
	}
	return out, nil
}

// patchOp is one property of a PROPPATCH, in the order of the document.
type patchOp struct {
	name   pname
	remove bool
	value  string
	nested bool // the value has elements, not only text
}

// parsePropertyUpdate reads a D:propertyupdate. Pure.
func parsePropertyUpdate(n *node) ([]patchOp, *davError) {
	if n == nil || !n.is(nsDAV, "propertyupdate") {
		return nil, errBadXML
	}
	var ops []patchOp
	for _, step := range n.children {
		remove := step.is(nsDAV, "remove")
		if !remove && !step.is(nsDAV, "set") {
			continue
		}
		for _, prop := range step.children {
			if !prop.is(nsDAV, "prop") {
				continue
			}
			for _, p := range prop.children {
				ops = append(ops, patchOp{name: pname{p.name.Space, p.name.Local}, remove: remove,
					value: p.text, nested: len(p.children) > 0})
			}
		}
	}
	if len(ops) == 0 {
		return nil, errBadXML
	}
	return ops, nil
}

const (
	maxDisplayName = 100
	maxOrder       = 1000000
)

// validDisplayName: 1 to 100 characters, no control nor hidden format
// character. Pure.
func validDisplayName(s string) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxDisplayName {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

// normalColour reads "#RRGGBB" or "#RRGGBBAA" and gives "#RRGGBBAA" in
// capitals. Pure.
func normalColour(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if (len(s) != 7 && len(s) != 9) || s[0] != '#' {
		return "", false
	}
	for _, c := range s[1:] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return "", false
		}
	}
	if len(s) == 7 {
		s += "FF"
	}
	return strings.ToUpper(s), true
}

// proppatchPlan decides a PROPPATCH on a target of kind k: what to keep,
// and each property's status. Only a collection's name, colour and order
// are kept, and only when every property is accepted (RFC 4918 9.2: all or
// nothing): one refused (403) makes the others 424. Pure.
//
// owner is false for a person the collection is shared with: their colour
// and order are kept in their own views, a name is refused (1.9.0).
func proppatchPlan(k targetKind, readOnly, owner bool, ops []patchOp) (addon.SyncProps, []int, bool) {
	var props addon.SyncProps
	statuses := make([]int, len(ops))
	ok := true
	for i, op := range ops {
		accepted := k == targetCollection && !readOnly && !op.nested
		if accepted {
			switch op.name {
			case pDisplayName:
				v := ""
				if !op.remove {
					accepted = validDisplayName(op.value)
					v = op.value
				}
				accepted = accepted && owner
				props.Name = &v
			case pColour:
				v := ""
				if !op.remove {
					v, accepted = normalColour(op.value)
				}
				props.Colour = &v
			case pOrder:
				v := 0
				if !op.remove {
					n, err := strconv.Atoi(strings.TrimSpace(op.value))
					accepted = err == nil && n >= 0 && n <= maxOrder
					v = n
				}
				props.Order = &v
			default:
				accepted = false
			}
		}
		statuses[i] = http.StatusOK
		if !accepted {
			statuses[i], ok = http.StatusForbidden, false
		}
	}
	if !ok {
		for i := range statuses {
			if statuses[i] == http.StatusOK {
				statuses[i] = http.StatusFailedDependency
			}
		}
		return addon.SyncProps{}, statuses, false
	}
	return props, statuses, true
}

func (c *call) proppatch() {
	n, err := readXML(c.r.Context(), c.r.Body)
	if err != nil {
		c.fail(err, false)
		return
	}
	ops, derr := parsePropertyUpdate(n)
	if derr != nil {
		writeError(c.w, derr)
		return
	}
	if c.t.kind != targetRoot && c.t.kind != targetPrincipal && c.t.kind != targetHome && !c.open() {
		return
	}
	owner := c.t.kind == targetCollection && c.col.Level == addonshare.Owner
	props, statuses, ok := proppatchPlan(c.t.kind, c.who.ReadOnly, owner, ops)
	if ok {
		if err := c.src.SetProps(c.r.Context(), c.who.ID, c.key(), props); err != nil {
			c.fail(err, false)
			return
		}
	}
	byStatus := map[int]int{} // a status, its index in stats
	var stats []propstat
	for i, op := range ops {
		at, seen := byStatus[statuses[i]]
		if !seen {
			at = len(stats)
			stats = append(stats, propstat{status: statuses[i]})
			byStatus[statuses[i]] = at
		}
		stats[at].props = append(stats[at].props, propOut{name: op.name})
	}
	ms := newMultistatus(c.w)
	ms.response(c.t.href(), stats)
	ms.finish("")
}
