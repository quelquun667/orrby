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
	targetCollection                   // "/calendars/<id>/<key>/": events, reminders, e-<id>, t-<id>
	targetItem                         // "/calendars/<id>/<key>/<name>"
)

// target is what a path names.
type target struct {
	kind  targetKind
	owner addon.UserID // all but the root
	key   string       // a collection or an item: the collection's key
	name  string       // an item: its name, decoded
}

// syncKind is the kind of the target's collection: "events" and "e-<id>"
// hold events, "reminders" and "t-<id>" to-dos.
func (t target) syncKind() addon.SyncKind {
	k, _ := keyKind(t.key)
	return k
}

// maxID is the largest id of an address: 2^53 - 1, the largest integer a
// JavaScript number holds exactly.
const maxID = 1<<53 - 1

// keyKind reads a collection's key (1.9.0): "events" and "reminders" are
// the person's own collections of before 1.9.0; "e-<id>" is any other
// calendar, "t-<id>" any other list of to-dos, the id written without a
// leading zero. Pure.
func keyKind(key string) (addon.SyncKind, bool) {
	switch key {
	case string(addon.SyncEvents):
		return addon.SyncEvents, true
	case string(addon.SyncReminders):
		return addon.SyncReminders, true
	}
	letter, id, found := strings.Cut(key, "-")
	if !found {
		return "", false
	}
	if _, ok := parseID(id); !ok {
		return "", false
	}
	switch letter {
	case "e":
		return addon.SyncEvents, true
	case "t":
		return addon.SyncReminders, true
	}
	return "", false
}

var errNoTarget = errors.New("caldav: no such address")

// parsePath reads p, a decoded path under the addon's address (without its
// prefix). A collection is named with or without its final slash; an item
// never with one. An id is the account's number, written without a leading
// zero, so that each address has one spelling; so is a collection's key
// (keyKind). Pure.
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
	key := segs[2]
	if _, ok := keyKind(key); !ok {
		return target{}, errNoTarget
	}
	switch {
	case len(segs) == 3:
		return target{kind: targetCollection, owner: id, key: key}, nil
	case len(segs) == 4 && !slash && calobj.ValidHref(segs[3]):
		return target{kind: targetItem, owner: id, key: key, name: segs[3]}, nil
	}
	return target{}, errNoTarget
}

func parseID(s string) (addon.UserID, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n > maxID || strconv.FormatInt(n, 10) != s {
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

func collectionHref(id addon.UserID, key string) string {
	return homeHref(id) + key + "/"
}

func itemHref(id addon.UserID, key, name string) string {
	return collectionHref(id, key) + escapeSegment(name)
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
		return collectionHref(t.owner, t.key)
	case targetItem:
		return itemHref(t.owner, t.key, t.name)
	}
	return rootHref()
}
