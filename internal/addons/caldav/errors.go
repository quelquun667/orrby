package caldav

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/calobj"
)

// davError is a refusal: its status, Orrby's code (in O:code) and the
// precondition the RFCs name (RFC 4918 section 16, RFC 4791 section 1.3),
// in Clark notation.
type davError struct {
	status  int
	code    string
	element string // "{DAV:}propfind-finite-depth"; "" for none
	href    string // no-uid-conflict: the address of the other resource; need-privileges: the resource
	// privilege is the privilege a need-privileges refusal names: "bind",
	// "write-content" or "unbind" (1.9.0).
	privilege string
}

// needPrivileges is the element of a write refused below Edit (RFC 3744
// section 7.1.1).
const needPrivileges = "{DAV:}need-privileges"

// readOnly refuses a write to a person below Edit: 403 need-privileges,
// naming the resource whose privilege is missing (the collection for bind
// and unbind, the item for write-content).
func readOnly(privilege, href string) *davError {
	return &davError{status: http.StatusForbidden, code: "caldav_read_only", element: needPrivileges, href: href, privilege: privilege}
}

func (e *davError) Error() string { return "caldav: " + e.code }

func refusal(status int, code, element string) *davError {
	return &davError{status: status, code: code, element: element}
}

// The refusals of the protocol itself; those of a source come with it.
var (
	errStopped         = refusal(http.StatusServiceUnavailable, "caldav_stopped", "")
	errBusy            = refusal(http.StatusServiceUnavailable, "caldav_busy", "")
	errBadBody         = refusal(http.StatusBadRequest, "caldav_unreadable_body", "")
	errUnauthenticated = refusal(http.StatusUnauthorized, "unauthenticated", "")
	errNotFound        = refusal(http.StatusNotFound, "caldav_not_found", "")
	errMethod          = refusal(http.StatusMethodNotAllowed, "caldav_method_not_allowed", "")
	errInternal        = refusal(http.StatusInternalServerError, "caldav_internal", "")
	errBadXML          = refusal(http.StatusBadRequest, "caldav_bad_xml", "")
	errXMLTooComplex   = refusal(http.StatusBadRequest, "caldav_xml_too_complex", "")
	errBodyTooLarge    = refusal(http.StatusRequestEntityTooLarge, "caldav_body_too_large", "")
	errBadDepth        = refusal(http.StatusBadRequest, "caldav_bad_depth", "")
	errDepthInfinity   = refusal(http.StatusForbidden, "caldav_depth_infinity", "{DAV:}propfind-finite-depth")
	errReport          = refusal(http.StatusForbidden, "caldav_unsupported_report", "{DAV:}supported-report")
	errTooManyHrefs    = refusal(http.StatusForbidden, "caldav_too_many_hrefs", "{DAV:}number-of-matches-within-limits")
	errFilter          = refusal(http.StatusForbidden, "caldav_unsupported_filter", "{"+nsCalDAV+"}supported-filter")
	errInvalidFilter   = refusal(http.StatusForbidden, "caldav_invalid_filter", "{"+nsCalDAV+"}valid-filter")
	errCollation       = refusal(http.StatusForbidden, "caldav_unsupported_collation", "{"+nsCalDAV+"}supported-collation")
	errSyncLevel       = refusal(http.StatusForbidden, "caldav_unsupported_sync_level", "{DAV:}sync-traversal-supported")
	errSyncToken       = refusal(http.StatusForbidden, "caldav_valid_sync_token", "{DAV:}valid-sync-token")
	errWrongType       = refusal(http.StatusForbidden, "caldav_wrong_type", "{"+nsCalDAV+"}supported-calendar-data")
	errResourceTooBig  = refusal(http.StatusRequestEntityTooLarge, "caldav_resource_too_large", "{"+nsCalDAV+"}max-resource-size")
	errNotOwner        = refusal(http.StatusForbidden, "caldav_not_owner", "")
)

// asDAVError converts what a source or calobj.Parse returned into the
// refusal to answer, nil for any other error. collection is the address of
// the collection, which a no-uid-conflict's href is in; item is the address
// of the item asked ("" for none), which a need-privileges write-content
// names.
func asDAVError(err error, collection, item string) *davError {
	var (
		de *davError
		se *addon.SyncError
		re *calobj.Refusal
	)
	switch {
	case errors.As(err, &de):
		return de
	case errors.As(err, &se):
		return fromFields(refused{se.Status, se.Code, se.Element, se.Href, se.Privilege}, collection, item)
	case errors.As(err, &re):
		return fromFields(refused{re.Status, re.Code, re.Element, re.Href, re.Privilege}, collection, item)
	case errors.Is(err, addon.ErrSyncNotFound):
		return errNotFound
	case errors.Is(err, addon.ErrStopped):
		// The Calendar or the Reminders removed during the request: the
		// collection is gone, not broken.
		return errStopped
	case errors.Is(err, addon.ErrSyncTokenInvalid):
		return errSyncToken
	case errors.Is(err, addon.ErrSyncNameRefused):
		// The plan refuses a name to anyone but the owner first; this is a
		// share changed between the two.
		return errNotOwner
	}
	return nil
}

// refused is the fields addon.SyncError and calobj.Refusal share.
type refused struct {
	status                         int
	code, element, name, privilege string
}

func fromFields(f refused, collection, item string) *davError {
	if f.status < 400 || f.status > 599 || f.code == "" {
		return nil
	}
	e := &davError{status: f.status, code: f.code, element: f.element}
	switch {
	case f.element == needPrivileges:
		e.privilege, e.href = f.privilege, collection
		if f.privilege == "write-content" && item != "" {
			e.href = item
		}
	case f.name != "":
		e.href = collection + escapeSegment(f.name)
	}
	return e
}

// privilegeName is the privilege a need-privileges names: one of those a
// write misses, write for any other. Pure.
func privilegeName(p string) string {
	switch p {
	case "bind", "write-content", "unbind":
		return p
	}
	return "write"
}

// writeError answers e as RFC 4918 section 8.7 says: a DAV:error body with
// the precondition, and Orrby's code.
func writeError(w http.ResponseWriter, e *davError) {
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<D:error xmlns:D="DAV:" xmlns:C="` + nsCalDAV + `" xmlns:O="` + nsOrrby + `">`)
	if e.element == needPrivileges {
		b.WriteString("<D:need-privileges><D:resource>" + href(e.href) + "<D:privilege><D:" + privilegeName(e.privilege) +
			"/></D:privilege></D:resource></D:need-privileges>")
	} else if ns, local, ok := splitClark(e.element); ok {
		name, decl := qname(ns, local)
		b.WriteString("<" + name + decl)
		if e.href != "" {
			b.WriteString("><D:href>" + esc(e.href) + "</D:href></" + name + ">")
		} else {
			b.WriteString("/>")
		}
	}
	b.WriteString("<O:code>" + esc(e.code) + "</O:code></D:error>")
	h := w.Header()
	h.Set("Content-Type", "application/xml; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(b.Len()))
	if e.status == http.StatusMethodNotAllowed && h.Get("Allow") == "" {
		h.Set("Allow", allowed)
	}
	w.WriteHeader(e.status)
	_, _ = w.Write([]byte(b.String()))
}

// splitClark reads "{ns}local". Pure.
func splitClark(s string) (ns, local string, ok bool) {
	rest, found := strings.CutPrefix(s, "{")
	if !found {
		return "", "", false
	}
	ns, local, ok = strings.Cut(rest, "}")
	return ns, local, ok && local != ""
}
