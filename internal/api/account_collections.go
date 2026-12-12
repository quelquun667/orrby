package api

// The calendars and the lists of reminders in the archive of GET
// /account/export and POST /account/import (1.9.0, format 2): one iCalendar
// file each, under calendar/ and reminders/, named in the manifest. The
// parts are read from, and written to, the components' own routes
// (GET /calendars, GET /calendars/{id}/export, POST /calendars,
// POST /calendars/{id}/import/<mode>, DELETE /calendars/{id}; /lists for the
// reminders), as the caller, through the core's in-process transport: the
// component decides what the caller owns. An archive of 1.8.0 (format 1)
// holds calendar.ics and reminders.ics, which go to the default calendar
// and the default list through the old routes (importAddon).

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/quelquun667/orrby/internal/addon"
)

// collectionKind describes the calendars or the lists of reminders of an
// exportPart.
type collectionKind struct {
	// Route is the component's collection route ("/calendars", "/lists"),
	// Key the field of its listing that holds them.
	Route, Key string
	// Dir is the folder of the archive; Item the iCalendar component
	// counted as one item.
	Dir, Item string
	// Reminders is the lists' kind: the manifest says "reminders" where it
	// says "events".
	Reminders bool
}

var (
	calendarKind = &collectionKind{Route: "/calendars", Key: "calendars", Dir: "calendar/", Item: "BEGIN:VEVENT"}
	reminderKind = &collectionKind{Route: "/lists", Key: "lists", Dir: "reminders/", Item: "BEGIN:VTODO", Reminders: true}
)

// Limits of the parts of an archive of calendars.
const (
	// maxArchiveCollections is the most collections of one kind an archive
	// holds (the components' cap of a person's own, 50).
	maxArchiveCollections = 50
	// maxCollectionsListing bounds the answer of a component's listing.
	maxCollectionsListing = 4 << 20
	// maxCollectionName is the longest file name, without ".ics".
	maxCollectionName = 100
)

// exportCollectionJSON is one calendar or list of the manifest. State is
// "error" (Error says why: http_<status>, no_room, too_large, failed) for
// one that could not be read: it has no file.
type exportCollectionJSON struct {
	File      string
	ID        string
	Name      string
	Colour    string
	Legacy    bool
	Items     int
	State     string
	Error     string
	reminders bool
}

// collectionWire is the manifest's form of a collection: the item count is
// "events" for a calendar and "reminders" for a list.
type collectionWire struct {
	File      string `json:"file"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Colour    string `json:"colour"`
	Legacy    bool   `json:"legacy"`
	Events    *int   `json:"events,omitempty"`
	Reminders *int   `json:"reminders,omitempty"`
	State     string `json:"state,omitempty"`
	Error     string `json:"error,omitempty"`
}

func (c exportCollectionJSON) MarshalJSON() ([]byte, error) {
	w := collectionWire{File: c.File, ID: c.ID, Name: c.Name, Colour: c.Colour, Legacy: c.Legacy, State: c.State, Error: c.Error}
	if c.reminders {
		w.Reminders = &c.Items
	} else {
		w.Events = &c.Items
	}
	return json.Marshal(w)
}

func (c *exportCollectionJSON) UnmarshalJSON(b []byte) error {
	var w collectionWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*c = exportCollectionJSON{File: w.File, ID: w.ID, Name: w.Name, Colour: w.Colour, Legacy: w.Legacy, State: w.State, Error: w.Error}
	switch {
	case w.Events != nil:
		c.Items = *w.Events
	case w.Reminders != nil:
		c.Items, c.reminders = *w.Reminders, true
	}
	return nil
}

// fetchedFile is one collection's export, spooled.
type fetchedFile struct {
	name string
	file *os.File
	size int64
}

// collectionInfo is the part of a component's listing the archive reads.
type collectionInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Legacy bool   `json:"legacy"`
	Colour string `json:"colour"`
	Level  string `json:"level"`
}

// defaultCollectionName is the name a calendar or list never named shows
// under, in the language of the request (the accounts have none of their
// own): French when the browser asks for it, else English.
func defaultCollectionName(k *collectionKind, lang string) string {
	fr := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "fr")
	switch {
	case k.Reminders && fr:
		return "Rappels"
	case k.Reminders:
		return "Reminders"
	case fr:
		return "Calendrier"
	}
	return "Calendar"
}

// collectionFileName is the name of a collection's file in the archive: its
// name (the default one when it has none) with / \ : * ? " < > | and the
// control characters turned into _, no space at either end, at most
// maxCollectionName characters, then ".ics". Two names equal without the
// case are told apart: "Work (2).ics". taken holds the lower-cased names
// given out, and is updated. Pure but for taken.
func collectionFileName(name, fallback string, taken map[string]bool) string {
	clean := func(s string) string {
		s = strings.Map(func(r rune) rune {
			if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' ||
				unicode.IsControl(r) || r == utf8.RuneError {
				return '_'
			}
			return r
		}, strings.ToValidUTF8(s, "_"))
		s = strings.TrimSpace(s)
		if r := []rune(s); len(r) > maxCollectionName {
			s = strings.TrimSpace(string(r[:maxCollectionName]))
		}
		return s
	}
	base := clean(name)
	if base == "" {
		base = clean(fallback)
	}
	out := base
	for n := 2; taken[strings.ToLower(out)+".ics"]; n++ {
		out = base + " (" + strconv.Itoa(n) + ")"
	}
	taken[strings.ToLower(out)+".ics"] = true
	return out + ".ics"
}

// addonRoute is the running handler of the addon id, or the manifest's state
// and error of a part that has none.
func (s *Server) addonRoute(id string) (h http.Handler, state, code string) {
	st := AddonAbsent
	if s.addons != nil {
		h, st = s.addons.Route(id)
	}
	switch {
	case st == AddonInError:
		return nil, "error", "addon_in_error"
	case st != AddonRunning || h == nil:
		return nil, "not_added", ""
	}
	return h, "", ""
}

// callAddon makes one request to the addon's handler as the caller, in
// process (addon.HandlerTransport: a panic answered 500), and returns its
// status and at most limit bytes of the answer.
func (s *Server) callAddon(ctx context.Context, h http.Handler, id, method, route, ctype string, body io.Reader, size, limit int64) (int, []byte, error) {
	prefix := "/api/v1/addons/" + id
	asCaller := http.HandlerFunc(func(w http.ResponseWriter, in *http.Request) { h.ServeHTTP(w, in.WithContext(ctx)) })
	req, err := http.NewRequestWithContext(ctx, method, prefix+route, body)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.ContentLength = size
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := addon.HandlerTransport(http.StripPrefix(prefix, asCaller)).RoundTrip(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return resp.StatusCode, answer, err
}

// listCollections reads the component's listing: the collections the
// caller owns, in its order.
func (s *Server) listCollections(ctx context.Context, h http.Handler, id string, k *collectionKind) ([]collectionInfo, int, error) {
	status, answer, err := s.callAddon(ctx, h, id, http.MethodGet, k.Route, "", nil, 0, maxCollectionsListing)
	if err != nil || status != http.StatusOK {
		return nil, status, err
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(answer, &got); err != nil {
		return nil, status, err
	}
	var all []collectionInfo
	if err := json.Unmarshal(got[k.Key], &all); err != nil {
		return nil, status, err
	}
	var mine []collectionInfo
	for _, c := range all {
		if c.Level == "owner" {
			mine = append(mine, c)
		}
	}
	return mine, status, nil
}

// fetchCollections makes the export of the calendars (or lists) the caller
// owns, each through GET <route>/{id}/export, as fetchAddonExport does for
// a whole addon. A collection that cannot be read is told on its row of the
// manifest and the others go on.
func (s *Server) fetchCollections(ctx context.Context, p exportPart, lang string) fetchedPart {
	k := p.Collection
	fp := fetchedPart{part: p, json: exportAddonJSON{ID: p.ID}, collections: []exportCollectionJSON{}}
	fail := func(code string) fetchedPart {
		fp.closeFiles()
		fp.files, fp.collections = nil, []exportCollectionJSON{}
		fp.json.State, fp.json.Error, fp.json.Path, fp.json.Items = "error", code, "", 0
		return fp
	}
	h, state, code := s.addonRoute(p.ID)
	switch {
	case state == "error":
		return fail(code)
	case state == "not_added":
		fp.json.State = "not_added"
		return fp
	}
	mine, status, err := s.listCollections(ctx, h, p.ID, k)
	switch {
	case err != nil && status == 0:
		s.logger.WarnContext(ctx, "addon export", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return fail("failed")
	case status != http.StatusOK:
		return fail("http_" + strconv.Itoa(status))
	case err != nil:
		return fail("invalid")
	}
	if len(mine) > maxArchiveCollections {
		mine = mine[:maxArchiveCollections]
	}
	taken := map[string]bool{}
	room := maxAddonExport
	for _, c := range mine {
		row := exportCollectionJSON{ID: c.ID, Name: c.Name, Colour: c.Colour, Legacy: c.Legacy, reminders: k.Reminders}
		name := collectionFileName(c.Name, defaultCollectionName(k, lang), taken)
		row.File = k.Dir + name
		f, size, errCode := s.spoolRoute(ctx, h, p.ID, k.Route+"/"+url.PathEscape(c.ID)+"/export", room)
		if errCode == "" {
			room -= size
			var n int
			if n, err = countICalItems(io.NewSectionReader(f, 0, size), k.Item); err != nil {
				_ = f.Close()
				errCode = "failed"
			} else {
				row.Items = n
				fp.files = append(fp.files, fetchedFile{name: row.File, file: f, size: size})
				fp.json.Items += n
				fp.size += size
			}
		}
		if errCode != "" {
			row.State, row.Error, row.File = "error", errCode, ""
		}
		fp.collections = append(fp.collections, row)
		if ctx.Err() != nil {
			fp.closeFiles()
			return fp
		}
	}
	fp.json.State, fp.json.Path = "exported", k.Dir
	return fp
}

// closeFiles closes the spooled files of a collections part.
func (fp *fetchedPart) closeFiles() {
	for _, f := range fp.files {
		_ = f.file.Close()
	}
	fp.files = nil
}

// spoolRoute reads GET route of the addon into a spool file of at most
// limit bytes, as fetchAddonExport does for its export. The code is "" when
// it worked, else why not (http_<status>, no_room, too_large, failed).
func (s *Server) spoolRoute(ctx context.Context, h http.Handler, id, route string, limit int64) (*os.File, int64, string) {
	prefix := "/api/v1/addons/" + id
	asCaller := http.HandlerFunc(func(w http.ResponseWriter, in *http.Request) { h.ServeHTTP(w, in.WithContext(ctx)) })
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, prefix+route, nil)
	if err != nil {
		return nil, 0, "failed"
	}
	resp, err := addon.HandlerTransport(http.StripPrefix(prefix, asCaller)).RoundTrip(req)
	if err != nil {
		s.logger.WarnContext(ctx, "addon export", slog.String("addon", id), slog.String("error", err.Error()))
		return nil, 0, "failed"
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, "http_" + strconv.Itoa(resp.StatusCode)
	}
	f, err := s.SpoolFile()
	if err != nil {
		s.logger.WarnContext(ctx, "addon export spool", slog.String("addon", id), slog.String("error", err.Error()))
		return nil, 0, "failed"
	}
	size, err := s.copyToSpool(f, resp.Body, limit+1)
	switch {
	case errors.Is(err, ErrNoRoom):
		_ = f.Close()
		return nil, 0, "no_room"
	case err != nil:
		s.logger.WarnContext(ctx, "addon export", slog.String("addon", id), slog.String("error", err.Error()))
		_ = f.Close()
		return nil, 0, "failed"
	case size > limit:
		_ = f.Close()
		return nil, 0, "too_large"
	}
	return f, size, ""
}

// ---- Import ----

// importCollection is one calendar or list of an archive's manifest, with
// its file when the archive holds it.
type importCollection struct {
	Row  exportCollectionJSON
	File *zip.File
}

// importCollectionFail is a calendar or list of the archive that did not
// come back, and why (too_many_calendars, too_many_lists, invalid_name,
// not_exported, missing, too_large, import_*, http_<status>, failed).
type importCollectionFail struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// planCollections reads the calendars and lists the manifest names (format
// 2) and the files of the archive: each file of calendar/ and reminders/ the
// manifest does not name is left out (importReasonNotListed).
func (plan *importPlan) planCollections(zr *zip.Reader) {
	for _, k := range []*collectionKind{calendarKind, reminderKind} {
		rows := plan.Manifest.Calendars
		if k.Reminders {
			rows = plan.Manifest.ReminderLists
		}
		byName := map[string]*zip.File{}
		for _, f := range zr.File {
			if strings.HasPrefix(f.Name, k.Dir) && f.Name != k.Dir {
				byName[f.Name] = f
			}
		}
		named := map[string]bool{}
		var got []importCollection
		for _, row := range rows {
			if len(got) >= maxArchiveCollections {
				break
			}
			ic := importCollection{Row: row}
			if row.State != "error" && row.File != "" && collectionEntryOK(k, row.File) && !named[row.File] {
				if f, ok := byName[row.File]; ok && (f.Method == zip.Store || f.Method == zip.Deflate) {
					ic.File = f
					named[row.File] = true
				}
			}
			got = append(got, ic)
		}
		for _, f := range zr.File {
			if strings.HasPrefix(f.Name, k.Dir) && f.Name != k.Dir && !strings.HasSuffix(f.Name, "/") && !named[f.Name] {
				plan.Skipped = append(plan.Skipped, importSkipJSON{Name: shortName(f.Name), Reason: importReasonNotListed})
			}
		}
		if k.Reminders {
			plan.ReminderLists = got
		} else {
			plan.Calendars = got
		}
	}
}

// collectionEntryOK reports whether name is a file a manifest may name: one
// "<name>.ics" straight under the kind's folder. Pure.
func collectionEntryOK(k *collectionKind, name string) bool {
	rest, ok := strings.CutPrefix(name, k.Dir)
	return ok && strings.HasSuffix(rest, ".ics") && len(rest) > len(".ics") && !strings.ContainsAny(rest, "/\\") && zipPathSafe(name)
}

// emptyCalendar is what a replace imports into a default calendar the
// archive does not hold: it empties it and keeps it (its CalDAV address).
const emptyCalendar = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Orrby//EN\r\nEND:VCALENDAR\r\n"

// importCollections brings the calendars (or lists) of a format 2 archive
// back, as the caller. "merge": each of the archive goes into the caller's
// own with the same id, else with the same name (without the case), else
// into a new one. "replace": the same match, the matched one emptied then
// filled (its shares kept), then the caller's own that the archive does not
// hold are deleted, shares with them, but for the default one, which is
// emptied and kept. The counts are those of the components' own imports,
// added up.
func (s *Server) importCollections(ctx context.Context, h http.Handler, plan importPlan, p exportPart, mode string, a *importAddonJSON) {
	k := p.Collection
	entries := plan.Calendars
	if k.Reminders {
		entries = plan.ReminderLists
	}
	if len(entries) == 0 && mode != "replace" {
		a.State = "not_in_archive"
		return
	}
	mine, status, err := s.listCollections(ctx, h, p.ID, k)
	if err != nil || status != http.StatusOK {
		if err != nil {
			s.logger.WarnContext(ctx, "import: an addon's collections", slog.String("addon", p.ID), slog.String("error", err.Error()))
		}
		a.State, a.Reason = "error", importReasonFailed
		if status != 0 && status != http.StatusOK {
			a.Reason = "http_" + strconv.Itoa(status)
		}
		return
	}
	used := map[string]bool{}
	find := func(row exportCollectionJSON) (collectionInfo, bool) {
		for _, c := range mine {
			if !used[c.ID] && row.ID != "" && c.ID == row.ID {
				return c, true
			}
		}
		for _, c := range mine {
			if !used[c.ID] && strings.EqualFold(c.Name, row.Name) {
				return c, true
			}
		}
		return collectionInfo{}, false
	}
	imported := 0
	fail := func(row exportCollectionJSON, reason string) {
		a.Failed = append(a.Failed, importCollectionFail{Name: row.Name, Reason: reason})
	}
	for _, e := range entries {
		target, found := find(e.Row)
		if found {
			used[target.ID] = true
		}
		switch {
		case e.Row.State == "error":
			fail(e.Row, "not_exported")
			continue
		case e.File == nil:
			fail(e.Row, "missing")
			continue
		case e.File.UncompressedSize64 > maxCalendarImport:
			fail(e.Row, "too_large")
			continue
		}
		if !found {
			id, reason := s.createCollection(ctx, h, p, e.Row)
			if reason != "" {
				fail(e.Row, reason)
				continue
			}
			target = collectionInfo{ID: id}
		}
		if reason := s.importIntoCollection(ctx, h, p, target.ID, mode, e.File, a); reason != "" {
			fail(e.Row, reason)
			continue
		}
		imported++
	}
	if mode == "replace" {
		for _, c := range mine {
			if used[c.ID] || ctx.Err() != nil {
				continue
			}
			if c.Legacy {
				if reason := s.postCollectionBody(ctx, h, p, c.ID, "replace", strings.NewReader(emptyCalendar), int64(len(emptyCalendar)), a); reason != "" {
					fail(exportCollectionJSON{Name: c.Name}, reason)
				}
				continue
			}
			st, _, err := s.callAddon(ctx, h, p.ID, http.MethodDelete, k.Route+"/"+url.PathEscape(c.ID), "", nil, 0, 1<<16)
			if err != nil || st != http.StatusNoContent {
				fail(exportCollectionJSON{Name: c.Name}, "delete_failed")
				continue
			}
			a.Removed++
		}
	}
	switch {
	case ctx.Err() != nil:
		a.State, a.Reason = "not_done", haltReason(ctx)
	case imported == 0 && len(a.Failed) > 0:
		a.State = "error"
		a.Reason = a.Failed[0].Reason
	default:
		a.State = "imported"
	}
}

// createCollection makes a new calendar or list from a manifest row. It
// returns its id, or why not (too_many_<kind>, invalid_name, http_<status>,
// failed).
func (s *Server) createCollection(ctx context.Context, h http.Handler, p exportPart, row exportCollectionJSON) (string, string) {
	k := p.Collection
	name := row.Name
	if strings.TrimSpace(name) == "" {
		// A calendar never named: the stem of its file, which the exporter
		// wrote in its own language ("Calendrier.ics").
		name = strings.TrimSuffix(strings.TrimPrefix(row.File, k.Dir), ".ics")
		if strings.TrimSpace(name) == "" {
			name = defaultCollectionName(k, "")
		}
	}
	body, _ := json.Marshal(map[string]string{"name": name, "colour": row.Colour})
	status, answer, err := s.callAddon(ctx, h, p.ID, http.MethodPost, k.Route, "application/json", bytes.NewReader(body), int64(len(body)), 1<<20)
	if err != nil {
		s.logger.WarnContext(ctx, "import: an addon's collection", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return "", importReasonFailed
	}
	if status == http.StatusUnprocessableEntity && row.Colour != "" {
		// A colour this server does not know: the name alone.
		body, _ = json.Marshal(map[string]string{"name": name})
		status, answer, err = s.callAddon(ctx, h, p.ID, http.MethodPost, k.Route, "application/json", bytes.NewReader(body), int64(len(body)), 1<<20)
		if err != nil {
			return "", importReasonFailed
		}
	}
	switch status {
	case http.StatusCreated, http.StatusOK:
		var got collectionInfo
		if json.Unmarshal(answer, &got) != nil || got.ID == "" {
			return "", importReasonFailed
		}
		return got.ID, ""
	case http.StatusConflict:
		if k.Reminders {
			return "", "too_many_lists"
		}
		return "", "too_many_calendars"
	case http.StatusUnprocessableEntity:
		return "", "invalid_name"
	}
	return "", "http_" + strconv.Itoa(status)
}

// importIntoCollection spools the archive's file and posts it to the
// collection's import route.
func (s *Server) importIntoCollection(ctx context.Context, h http.Handler, p exportPart, id, mode string, f *zip.File, a *importAddonJSON) string {
	body, size, err := s.spoolImport(maxCalendarImport+(64<<20), func(w io.Writer) error {
		rc, err := f.Open()
		if err != nil {
			return err
		}
		defer func() { _ = rc.Close() }()
		_, err = io.Copy(w, io.LimitReader(ctxReader{ctx: ctx, r: rc}, int64(f.UncompressedSize64)+1)) //nolint:gosec // bounded
		return err
	})
	if err != nil {
		s.logger.WarnContext(ctx, "import: an addon's part", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return importReasonFailed
	}
	defer func() { _ = body.Close() }()
	return s.postCollectionBody(ctx, h, p, id, mode, io.NewSectionReader(body, 0, size), size, a)
}

// postCollectionBody posts one iCalendar body to POST <route>/{id}/import/<mode>
// and adds the component's counts to a. It returns why it failed, or "".
func (s *Server) postCollectionBody(ctx context.Context, h http.Handler, p exportPart, id, mode string, body io.Reader, size int64, a *importAddonJSON) string {
	route := p.Collection.Route + "/" + url.PathEscape(id) + "/import/" + mode
	status, answer, err := s.callAddon(ctx, h, p.ID, http.MethodPost, route, "text/calendar", body, size, 1<<20)
	if err != nil {
		s.logger.WarnContext(ctx, "import: an addon's part", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return importReasonFailed
	}
	if status != http.StatusOK {
		reason := "http_" + strconv.Itoa(status)
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(answer, &e) == nil && strings.HasPrefix(e.Error.Code, "import_") {
			reason = e.Error.Code
		}
		// The component's own error, as it answered (the first one).
		var whole struct {
			Error json.RawMessage `json:"error"`
		}
		if a.Error == nil && json.Unmarshal(answer, &whole) == nil && len(whole.Error) > 0 {
			a.Error = whole.Error
		}
		return reason
	}
	if !a.absorb(answer) {
		return "invalid"
	}
	return ""
}

// absorb adds a component's import answer to the part's counts and lists.
// It reports false for an answer that is not one.
func (a *importAddonJSON) absorb(answer []byte) bool {
	var got struct {
		Added      int               `json:"added"`
		Updated    int               `json:"updated"`
		Unchanged  int               `json:"unchanged"`
		Skipped    []json.RawMessage `json:"skipped"`
		Simplified []json.RawMessage `json:"simplified"`
		More       int               `json:"more"`
	}
	if err := json.Unmarshal(answer, &got); err != nil {
		return false
	}
	a.Added += got.Added
	a.Updated += got.Updated
	a.Unchanged += got.Unchanged
	a.More += got.More
	for _, raw := range got.Skipped {
		if len(a.Skipped) >= importListMost {
			a.More++
			continue
		}
		a.Skipped = append(a.Skipped, raw)
	}
	for _, raw := range got.Simplified {
		if len(a.Simplified) >= importListMost {
			a.More++
			continue
		}
		a.Simplified = append(a.Simplified, raw)
	}
	return true
}
