package caldav

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// prefix is the addon's address, which every href starts with: an absolute
// path, so that nothing is rewritten behind a reverse proxy.
const prefix = "/api/v1/addons/" + ID

type targetKind int

const (
	targetRoot       targetKind = iota // "/": current-user-principal
	targetPrincipal                    // "/principals/<id>/"
	targetHome                         // "/calendars/<id>/": calendar-home-set
	targetCollection                   // "/calendars/<id>/events/" or ".../reminders/"
	targetItem                         // "/calendars/<id>/<collection>/<name>"
)

// target is what a path names.
type target struct {
	kind  targetKind
	owner addon.UserID   // all but the root
	coll  addon.SyncKind // a collection or an item
	name  string         // an item: its name, decoded
}

var errNoTarget = errors.New("caldav: no such address")

// parsePath reads p, a decoded path under the addon's address (without its
// prefix). A collection is named with or without its final slash; an item
// never with one. An id is the account's number, written without a leading
// zero, so that each address has one spelling. Pure.
func parsePath(p string) (target, error) {
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	slash := false
	if segs[len(segs)-1] == "" {
		segs, slash = segs[:len(segs)-1], true
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return target{}, errNoTarget
		}
	}
	if len(segs) == 0 {
		return target{kind: targetRoot}, nil
	}
	if len(segs) < 2 {
		return target{}, errNoTarget
	}
	id, ok := parseID(segs[1])
	if !ok {
		return target{}, errNoTarget
	}
	switch {
	case segs[0] == "principals" && len(segs) == 2:
		return target{kind: targetPrincipal, owner: id}, nil
	case segs[0] != "calendars":
		return target{}, errNoTarget
	case len(segs) == 2:
		return target{kind: targetHome, owner: id}, nil
	}
	coll := addon.SyncKind(segs[2])
	if coll != addon.SyncEvents && coll != addon.SyncReminders {
		return target{}, errNoTarget
	}
	switch {
	case len(segs) == 3:
		return target{kind: targetCollection, owner: id, coll: coll}, nil
	case len(segs) == 4 && !slash && calobj.ValidHref(segs[3]):
		return target{kind: targetItem, owner: id, coll: coll, name: segs[3]}, nil
	}
	return target{}, errNoTarget
}

func parseID(s string) (addon.UserID, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0, false
	}
	return addon.UserID(n), true
}

// hrefTarget reads an href a client sent (in a multiget): an absolute path
// or a whole URL, of which only the path counts, decoded. Pure.
func hrefTarget(href string) (target, bool) {
	u, err := url.Parse(strings.TrimSpace(href))
	if err != nil {
		return target{}, false
	}
	rest, ok := strings.CutPrefix(u.Path, prefix+"/")
	if !ok {
		return target{}, false
	}
	t, err := parsePath(rest)
	return t, err == nil
}

func idString(id addon.UserID) string { return strconv.FormatInt(int64(id), 10) }

func rootHref() string                     { return prefix + "/" }
func principalHref(id addon.UserID) string { return prefix + "/principals/" + idString(id) + "/" }
func homeHref(id addon.UserID) string      { return prefix + "/calendars/" + idString(id) + "/" }

func collectionHref(id addon.UserID, kind addon.SyncKind) string {
	return homeHref(id) + string(kind) + "/"
}

func itemHref(id addon.UserID, kind addon.SyncKind, name string) string {
	return collectionHref(id, kind) + escapeSegment(name)
}

// escapeSegment writes a name as one path segment.
func escapeSegment(name string) string { return url.PathEscape(name) }

// href is the address of the target.
func (t target) href() string {
	switch t.kind {
	case targetPrincipal:
		return principalHref(t.owner)
	case targetHome:
		return homeHref(t.owner)
	case targetCollection:
		return collectionHref(t.owner, t.coll)
	case targetItem:
		return itemHref(t.owner, t.coll, t.name)
	}
	return rootHref()
}
