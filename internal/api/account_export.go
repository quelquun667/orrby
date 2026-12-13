package api

// GET /account/export: everything a person owns, in one zip written while
// it is sent (owner's decision, 2026-12-04). The files of their personal
// space under files/, the exports of the addons that have one (notes/,
// calendar/ and reminders/, one iCalendar file per calendar or list, each
// the answer of the addon's own GET /export), a manifest (orrby-export.json) and a README.txt. And the
// administrator's switch that turns exports off: this archive and the
// addons' exports, never the imports.
//
// POST /account/export: the same archive encrypted with a passphrase (age,
// scrypt), sent as orrby-<name>-<date>.zip.age. The passphrase comes in the
// body, from a form the page submits (or JSON): never in the address, which
// logs and the browser's history keep. A form's answer is saved by the
// browser as it arrives, where a fetch would hold all of it in memory; the
// cross-site forms are refused by checkOrigin, as every unsafe request.

import (
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/agecrypt"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/db/store"
)

// settingPersonalExport is the key of personalExport: "true" or "false".
// While it is never written, the setup's audience decides (personalExportOf).
const settingPersonalExport = "personal_export"

// errExportDisabled answers an export while the administrator turned them
// off. It says what the switch does not stop: the files a person can open
// can still be downloaded one by one, or synced.
var errExportDisabled = &apiError{status: http.StatusForbidden, code: "export_disabled",
	message: "An administrator turned exports off on this server. This does not stop you from downloading, " +
		"one by one, or syncing the files you can open."}

// errExportRunning answers a second export of the same person while the
// first one is still being sent.
var errExportRunning = &apiError{status: http.StatusConflict, code: "export_running",
	message: "An export of your data is already being made. Wait until it ends."}

// errExportTooLarge answers an export whose personal space is over the
// bounds of one zip (defaultZipLimits): the code of a zip's, a message of
// its own, since nothing can be chosen here.
var errExportTooLarge = &apiError{status: http.StatusUnprocessableEntity, code: "zip_too_large",
	message: "Your space has too many items to export in one archive: at most " +
		strconv.Itoa(defaultZipLimits.Entries) + " items and " +
		strconv.FormatInt(defaultZipLimits.Bytes>>30, 10) + " GB. " +
		"Download your folders one by one instead."}

// minExportPassphrase is the fewest characters of the passphrase of an
// encrypted archive, with no rule on their kinds: a short sentence does.
const minExportPassphrase = 12

// errPassphraseTooShort answers an encrypted export whose passphrase is
// under minExportPassphrase characters.
var errPassphraseTooShort = &apiError{status: http.StatusBadRequest, code: "passphrase_too_short",
	message: "The passphrase must have at least " + strconv.Itoa(minExportPassphrase) +
		" characters. A short sentence works well."}

// errPassphraseInvalid answers a passphrase that is not text: invalid
// UTF-8, or a control character such as a NUL byte. A browser's form never
// sends one.
var errPassphraseInvalid = &apiError{status: http.StatusBadRequest, code: "passphrase_invalid",
	message: "The passphrase must be plain text, without control characters."}

// exportPassphraseError reports why p may not protect an archive, or nil.
// Its characters are counted once spaces at both ends are trimmed and it is
// normalized (NFC), so that a letter and its separate accent count once;
// one made only of spaces or invisible characters (Unicode space
// separators and format characters) is too short whatever its length. The
// key is still derived from p as sent: `age -d` gets what the person types.
// Pure.
func exportPassphraseError(p string) error {
	if !utf8.ValidString(p) {
		return errPassphraseInvalid
	}
	visible := false
	for _, c := range p {
		if unicode.IsControl(c) {
			return errPassphraseInvalid
		}
		if !unicode.IsSpace(c) && !unicode.In(c, unicode.Zs, unicode.Cf) {
			visible = true
		}
	}
	if !visible || utf8.RuneCountInString(norm.NFC.String(strings.TrimSpace(p))) < minExportPassphrase {
		return errPassphraseTooShort
	}
	return nil
}

// exportPassphraseOK reports whether p may protect an archive. Pure.
func exportPassphraseOK(p string) bool {
	return exportPassphraseError(p) == nil
}

// readExportPassphrase reads the passphrase of POST /account/export's
// body, a form or JSON (exportPassphraseRequest); false once it answered.
// The request's form maps are emptied: the passphrase must not stay in
// them for the whole export. JSON's decoder would turn invalid UTF-8 into
// U+FFFD, and so the same bytes into another key than a form's: such a
// value is passed on as sent, to be refused (exportPassphraseError).
func readExportPassphrase(w http.ResponseWriter, r *http.Request) (string, bool) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/x-www-form-urlencoded" {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		if err := r.ParseForm(); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "The request body is not a valid form.")
			return "", false
		}
		p := r.PostForm.Get("passphrase")
		r.PostForm, r.Form = nil, nil
		return p, true
	}
	var req struct {
		Passphrase json.RawMessage `json:"passphrase"`
	}
	if !decodeJSON(w, r, &req) {
		return "", false
	}
	if len(req.Passphrase) == 0 {
		return "", true
	}
	if !utf8.Valid(req.Passphrase) {
		return string(req.Passphrase), true
	}
	var p *string
	if err := json.Unmarshal(req.Passphrase, &p); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
		return "", false
	}
	if p == nil {
		return "", true
	}
	return *p, true
}

// exportPassphraseRequest is the body of POST /account/export, as JSON or
// as a form (application/x-www-form-urlencoded, field passphrase).
type exportPassphraseRequest struct {
	Passphrase string `json:"passphrase"`
}

// personalExportOf is whether exports are on: the stored value (has) when
// it is "true" or "false", else the default of the setup's audience: on for
// a home server ("personal"), off for a team ("team"): in a company, nobody
// should take all the data out in one click. Pure.
func personalExportOf(audience, stored string, has bool) bool {
	if has {
		switch stored {
		case "true":
			return true
		case "false":
			return false
		}
	}
	return audience != "team"
}

// personalExportOn reads the switch (personalExportOf).
func (s *Server) personalExportOn(ctx context.Context) (bool, error) {
	audience, err := s.setting(ctx, "audience", "personal")
	if err != nil {
		return false, err
	}
	v, err := s.q.GetSetting(ctx, settingPersonalExport)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return personalExportOf(audience, v, err == nil), nil
}

// addonExportPath reports whether rest, the path an addon's handler gets
// (under /api/v1/addons/{id}, already a clean path: serveAddon refuses the
// others), is an export of the addon, whatever the method and with or
// without a final slash: the whole addon's, GET /export, or one calendar's
// or list's, GET /calendars/{cid}/export and GET /lists/{lid}/export
// (1.9.0, issue #119), whatever {cid} holds. Pure.
func addonExportPath(rest string) bool {
	rest = strings.TrimSuffix(rest, "/")
	if rest == "/export" {
		return true
	}
	for _, prefix := range collectionRoutes {
		if cid, ok := strings.CutPrefix(rest, prefix); ok {
			if cid, ok = strings.CutSuffix(cid, "/export"); ok && cid != "" {
				return true
			}
		}
	}
	return false
}

// addonExportRefused reports whether a request of an addon's API on rest is
// refused because exports are off (on false): its export only. Pure.
func addonExportRefused(rest string, on bool) bool {
	return !on && addonExportPath(rest)
}

// exportPart is one addon's part of the archive.
type exportPart struct {
	ID string
	// Name is the entry of the archive: a folder (ending with "/") for an
	// addon whose export is a zip, unpacked there; a file otherwise.
	Name string
	// Item is the iCalendar component counted as one item ("" for a zip,
	// whose items are its .md files).
	Item string
	// Collection is set for the addons that hold several calendars (or
	// lists) of a person: one file each under Name's folder (1.9.0).
	Collection *collectionKind
}

// exportParts are the addons whose export goes in the archive, in order.
var exportParts = []exportPart{
	{ID: "notes", Name: "notes/"},
	{ID: "calendar", Name: "calendar/", Item: "BEGIN:VEVENT", Collection: calendarKind},
	{ID: "reminders", Name: "reminders/", Item: "BEGIN:VTODO", Collection: reminderKind},
}

// maxAddonExport bounds what one addon's export may weigh in the archive;
// the spool file it waits in is on the server's disk.
var maxAddonExport int64 = 1 << 30

// maxAddonExportEntries bounds the entries of an addon's zip unpacked in
// the archive.
const maxAddonExportEntries = 50_000

// exportManifestJSON is orrby-export.json.
type exportManifestJSON struct {
	Format       int               `json:"format"`
	OrrbyVersion string            `json:"orrbyVersion"`
	CreatedAt    string            `json:"createdAt"`
	Username     string            `json:"username"`
	Files        exportFilesJSON   `json:"files"`
	Addons       []exportAddonJSON `json:"addons"`
	// Calendars and ReminderLists are the files of calendar/ and
	// reminders/, one per calendar or list the person owns (format 2).
	Calendars     []exportCollectionJSON `json:"calendars"`
	ReminderLists []exportCollectionJSON `json:"reminderLists"`
}

// exportFilesJSON counts the files part: the personal space's files and
// folders written, and the files' bytes.
type exportFilesJSON struct {
	Path          string `json:"path"`
	PersonalSpace bool   `json:"personalSpace"`
	Files         int    `json:"files"`
	Folders       int    `json:"folders"`
	Bytes         int64  `json:"bytes"`
}

// exportAddonJSON is one addon's part. State is "exported", "not_added"
// (absent from this server) or "error" (Error says why: addon_in_error,
// http_<status>, no_room, too_large, invalid, failed).
type exportAddonJSON struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Path  string `json:"path,omitempty"`
	Items int    `json:"items"`
	Error string `json:"error,omitempty"`
}

// exportReadme is README.txt.
const exportReadme = `Orrby export
============

This archive holds everything you own on an Orrby server:

- files/            the files and folders of your personal space, as they are
                    now (no older versions, nothing from the trash). Team
                    spaces are not in it: they belong to the team.
- notes/            your notes, one Markdown file per note, a folder per
                    notebook.
- calendar/         your calendars, one iCalendar file each.
- reminders/        your lists of reminders, one iCalendar file each.
- orrby-export.json what this archive holds, and the components that were
                    not added or did not answer.

A component that is not added on the server has no part here.

To bring it back, open My account on an Orrby server and import this
archive. Calendar and reminders files also open in other calendar apps, and
notes in any Markdown editor.
`

// exportReadmeEncrypted is the part of README.txt of an archive sent
// encrypted, name being the zip's name (the file is name + ".age").
func exportReadmeEncrypted(name string) string {
	return `
This archive was downloaded protected with a passphrase, as the file

    ` + name + `.age

Orrby opens it again: import it with its passphrase. To open it without
Orrby, use the age tool (https://age-encryption.org), which asks for the
passphrase:

    age -d -o ` + name + ` ` + name + `.age

Orrby does not keep the passphrase: without it, nobody can open the file.
`
}

// maxAccountExports is how many exports are made at once on the whole
// server, whoever asks: each plans up to 50,000 nodes in memory and spools
// each addon's export on the disk, on top of its slot among the zips.
const maxAccountExports = 2

// exportLocks holds the accounts whose export is being made: one at a time
// per person, and maxAccountExports at a time for the server (slots).
type exportLocks struct {
	mu      sync.Mutex
	running map[int64]bool
	slots   int
}

// takeSlot takes one of the server's maxAccountExports slots, or reports
// false when all are taken.
func (l *exportLocks) takeSlot() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.slots >= maxAccountExports {
		return false
	}
	l.slots++
	return true
}

func (l *exportLocks) releaseSlot() {
	l.mu.Lock()
	l.slots--
	l.mu.Unlock()
}

// take marks userID's export as running, or reports false when one is.
func (l *exportLocks) take(userID int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.running[userID] {
		return false
	}
	if l.running == nil {
		l.running = map[int64]bool{}
	}
	l.running[userID] = true
	return true
}

func (l *exportLocks) release(userID int64) {
	l.mu.Lock()
	delete(l.running, userID)
	l.mu.Unlock()
}

// fetchedPart is one addon's export, read before the first byte is sent.
type fetchedPart struct {
	part exportPart
	json exportAddonJSON
	file *os.File
	size int64
	zip  *zip.Reader
	// files and collections are a part of calendars or lists: each one's
	// export, and its row of the manifest.
	files       []fetchedFile
	collections []exportCollectionJSON
}

// accountExportEncrypted: POST /account/export, the archive encrypted with
// the passphrase of the body (exportPassphraseRequest). A passphrase in the
// address is refused, so that a client that put it there learns it at once.
func (s *Server) accountExportEncrypted(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("passphrase") {
		writeError(w, http.StatusBadRequest, "bad_request", "Send the passphrase in the body, never in the address.")
		return
	}
	passphrase, ok := readExportPassphrase(w, r)
	if !ok {
		return
	}
	s.serveAccountExport(w, r, passphrase, true)
}

// accountExport: GET /account/export, the archive as a plain zip. A
// passphrase in the address is refused, never answered with an archive in
// the clear: whoever put it there wanted it encrypted.
func (s *Server) accountExport(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("passphrase") {
		writeError(w, http.StatusBadRequest, "bad_request", "Send the passphrase in the body of a POST, never in the address.")
		return
	}
	s.serveAccountExport(w, r, "", false)
}

// serveAccountExport (owner's decision, 2026-12-04). Only
// the caller's own data: their personal space, and each addon's export
// made as them. Refused while exports are off (403 export_disabled); one
// at a time per person (409 export_running); maxAccountExports at a time on
// the server, and a slot of the zips of the server (503 busy). The tree is planned, and the addons' exports read,
// before the first byte; past it an error cuts the connection, as a zip's.
func (s *Server) serveAccountExport(w http.ResponseWriter, r *http.Request, passphrase string, encrypted bool) {
	ctx := r.Context()
	sess := currentSession(r)
	on, err := s.personalExportOn(ctx)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !on {
		s.writeTxError(w, r, errExportDisabled)
		return
	}
	if encrypted {
		if err := exportPassphraseError(passphrase); err != nil {
			s.writeTxError(w, r, err)
			return
		}
	}
	if !s.exports.take(sess.user.ID) {
		s.writeTxError(w, r, errExportRunning)
		return
	}
	defer s.exports.release(sess.user.ID)
	if !s.exports.takeSlot() {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "busy", "Too many exports are being made right now. Try again in a few seconds.")
		return
	}
	defer s.exports.releaseSlot()
	release, ok := s.zipSlot(w, r)
	if !ok {
		return
	}
	defer release()

	rc := http.NewResponseController(w)
	start := time.Now()
	extend := func(size int64) {
		if err := rc.SetWriteDeadline(zipEntryDeadline(start, time.Now(), size)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.logger.WarnContext(ctx, "extend the export deadline", slog.String("error", err.Error()))
		}
	}
	extend(0)

	root, plan, hasSpace, err := s.exportPlan(ctx, sess.user)
	if errors.Is(err, errZipTooLarge) {
		err = errExportTooLarge
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	parts := make([]fetchedPart, 0, len(exportParts))
	defer func() {
		for _, p := range parts {
			if p.file != nil {
				_ = p.file.Close()
			}
			p.closeFiles()
		}
	}()
	for _, p := range exportParts {
		extend(0)
		fp := s.fetchAddonExport(ctx, p, r.Header.Get("Accept-Language"))
		parts = append(parts, fp)
		if ctx.Err() != nil {
			return
		}
	}

	now := s.now().UTC()
	name := "orrby-" + sess.user.Username + "-" + now.Format(time.DateOnly) + ".zip"
	readme, ctype := exportReadme, "application/zip"
	if encrypted {
		readme += exportReadmeEncrypted(name)
		name, ctype = name+".age", "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ctype)
	h.Set("Content-Disposition", contentDisposition(name))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "no-store")

	manifest := exportManifestJSON{Format: exportFormat, OrrbyVersion: s.version, CreatedAt: now.Format(time.RFC3339),
		Username: sess.user.Username, Files: exportFilesJSON{Path: "files/", PersonalSpace: hasSpace},
		Calendars: []exportCollectionJSON{}, ReminderLists: []exportCollectionJSON{}}
	var out io.Writer = w
	var sealed io.WriteCloser
	if encrypted {
		// The key is derived (scrypt, about a second) and age's header
		// written: the answer starts here. One derivation at a time on the
		// server (agecrypt): if another is running, nothing is sent yet.
		if sealed, err = agecrypt.TryEncrypt(w, passphrase); errors.Is(err, agecrypt.ErrBusy) {
			h.Del("Content-Disposition")
			h.Set("Retry-After", "2")
			writeError(w, http.StatusServiceUnavailable, "busy", "Another archive is being protected right now. Try again in a few seconds.")
			return
		} else if err != nil {
			s.internalError(w, r, err)
			return
		}
		out = sealed
	}
	// From the first byte on, the line is written whatever ends the answer:
	// the whole archive (done), a client that left (cancelled), an error
	// (failed). The panic that cuts the connection runs this too.
	state := exportFailed
	defer func() { s.auditExport(r, sess.user, manifest, encrypted, state) }()
	err = s.writeAccountExport(ctx, out, sess.user, root, plan, parts, &manifest, readme, extend)
	if err == nil && sealed != nil {
		err = sealed.Close()
	}
	if err != nil {
		if ctx.Err() != nil {
			state = exportCancelled
			s.logger.InfoContext(ctx, "export stopped: the connection is gone")
		} else {
			s.logger.WarnContext(ctx, "export stopped", slog.String("error", err.Error()))
		}
		panic(http.ErrAbortHandler)
	}
	state = exportDone
}

// How an archive's answer ended, as the audit line says it.
const (
	exportDone      = "done"
	exportCancelled = "cancelled"
	exportFailed    = "failed"
)

// auditExport writes the line of the archive, even when the request's
// session ended meanwhile (a client that cuts at 99 % leaves its trace).
func (s *Server) auditExport(r *http.Request, u store.User, m exportManifestJSON, encrypted bool, state string) {
	s.auditAloneAll(r, []audit.Event{exportEvent(u, m, encrypted, state)})
}

// exportEvent is the line of the audit log of an archive sent: who, how it
// ended (no reason when whole; else cancelled or failed), and how many items it held; nothing of
// their names nor content, and of an encrypted one only that it was (never
// the passphrase). Pure.
func exportEvent(u store.User, m exportManifestJSON, encrypted bool, state string) audit.Event {
	addons, items := 0, 0
	for _, a := range m.Addons {
		if a.State == "exported" {
			addons++
			items += a.Items
		}
	}
	details := map[string]any{
		"files": m.Files.Files, "folders": m.Files.Folders, "bytes": m.Files.Bytes, "addons": addons, "items": items,
	}
	if encrypted {
		details["encrypted"] = true
	}
	if state != exportDone {
		details["reason"] = state
	}
	return audit.Event{Action: audit.AccountExport, Actor: actorOf(u), Target: userTarget(u), Details: details}
}

// writeAccountExport writes the archive to w: files/, the addons' parts,
// then the manifest (with what was really written) and the README.
func (s *Server) writeAccountExport(ctx context.Context, w io.Writer, user store.User, root zipRoot, plan zipPlan,
	parts []fetchedPart, manifest *exportManifestJSON, readme string, extend func(int64)) error {
	zw := newZipWriter(w)
	now := s.now()
	if err := exportDir(zw, "files/", now); err != nil {
		return err
	}
	rights := zipRights{s: s, user: user}
	files := &manifest.Files
	err := writeZipEntries(ctx, zw, plan.Entries, nil, func(e zipEntry) (io.ReadCloser, error) {
		if ok, err := rights.canList(ctx, e.Node); err != nil || !ok {
			return nil, cmp.Or(err, errZipSkip)
		}
		rc, err := s.openZipEntry(ctx, root, e.Node)
		if err == nil {
			files.Files++
			files.Bytes += max(e.Node.Size, 0)
		}
		return rc, err
	}, func(e zipEntry) {
		if e.Node.IsDir {
			files.Folders++
		}
		extend(e.Node.Size)
	})
	if err != nil {
		return err
	}
	for _, p := range parts {
		if p.file != nil {
			extend(p.size)
			if err := writeExportPart(ctx, zw, p, now); err != nil {
				return err
			}
		}
		if p.part.Collection != nil {
			if err := writeCollectionsPart(ctx, zw, p, now, extend); err != nil {
				return err
			}
			if p.part.Collection.Reminders {
				manifest.ReminderLists = p.collections
			} else {
				manifest.Calendars = p.collections
			}
		}
		manifest.Addons = append(manifest.Addons, p.json)
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		body []byte
	}{{"orrby-export.json", append(body, '\n')}, {"README.txt", []byte(readme)}} {
		dst, err := zw.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: now.UTC()})
		if err != nil {
			return err
		}
		if _, err := dst.Write(f.body); err != nil {
			return err
		}
	}
	return zw.Close()
}

// exportFormat is the format of orrby-export.json this version writes: 2
// since the calendars and lists are one file each (1.9.0). An archive of 1
// (calendar.ics, reminders.ics) is still read.
const exportFormat = 2

// writeCollectionsPart writes a part of calendars or lists: its folder, then
// each file. A part that is not exported has none.
func writeCollectionsPart(ctx context.Context, zw *zip.Writer, p fetchedPart, now time.Time, extend func(int64)) error {
	if p.json.State != "exported" {
		return nil
	}
	if err := exportDir(zw, p.part.Name, now); err != nil {
		return err
	}
	for _, f := range p.files {
		extend(f.size)
		if _, err := f.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		dst, err := zw.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: now.UTC()})
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, ctxReader{ctx: ctx, r: f.file}); err != nil {
			return err
		}
	}
	return nil
}

// exportDir writes the folder entry name.
func exportDir(zw *zip.Writer, name string, now time.Time) error {
	_, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: now.UTC()})
	return err
}

// writeExportPart writes one addon's export: its zip unpacked under the
// part's folder (each entry copied as it is compressed), or its file.
func writeExportPart(ctx context.Context, zw *zip.Writer, p fetchedPart, now time.Time) error {
	if p.zip == nil {
		if _, err := p.file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		dst, err := zw.CreateHeader(&zip.FileHeader{Name: p.part.Name, Method: zip.Deflate, Modified: now.UTC()})
		if err != nil {
			return err
		}
		_, err = io.Copy(dst, ctxReader{ctx: ctx, r: p.file})
		return err
	}
	if err := exportDir(zw, p.part.Name, now); err != nil {
		return err
	}
	names := newExportNames(p.part.Name)
	for _, f := range p.zip.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name, ok := exportEntryName(p.part.Name, f.Name)
		if !ok || (f.Method != zip.Store && f.Method != zip.Deflate) {
			continue
		}
		// The addon's own names go through the rules of the rest of the
		// archive (zipSegment: full width, Windows' device names, a dot at
		// the end; zipFolder: a name taken, whatever its case).
		name, ok = names.claim(strings.TrimPrefix(name, p.part.Name))
		if !ok {
			continue
		}
		// Only what the copy needs, never the addon's own header: its Extra
		// may hold another name (Info-ZIP's Unicode Path, 0x7075) that an
		// unzip tool would read before the checked one.
		fh := zip.FileHeader{Name: name, Method: f.Method, CRC32: f.CRC32, CompressedSize64: f.CompressedSize64,
			UncompressedSize64: f.UncompressedSize64, Modified: f.Modified}
		// CreateRaw writes the MS-DOS date and time as given and ignores
		// Modified: without them, every note read 1980 in an unzip tool.
		fh.ModifiedDate, fh.ModifiedTime = f.ModifiedDate, f.ModifiedTime //nolint:staticcheck // CreateRaw reads only these two, never Modified
		if strings.HasSuffix(name, "/") {
			if _, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: fh.Modified}); err != nil {
				return err
			}
			continue
		}
		src, err := f.OpenRaw()
		if err != nil {
			return err
		}
		dst, err := zw.CreateRaw(&fh)
		if err != nil {
			return err
		}
		if _, err := io.Copy(dst, ctxReader{ctx: ctx, r: src}); err != nil {
			return err
		}
	}
	return nil
}

// exportNames hands out the names of the entries of one addon's zip unpacked
// under dir, each folder once, with the rules of files/ (zipFolder).
type exportNames struct {
	dir     string
	dirs    map[string]string    // an original folder path, no "/" at the end -> its name in the archive
	folders map[string]zipFolder // a folder's name in the archive -> the names it holds
	written map[string]bool      // the folders already written
}

func newExportNames(dir string) *exportNames {
	return &exportNames{dir: dir, dirs: map[string]string{}, folders: map[string]zipFolder{}, written: map[string]bool{}}
}

// claim is the name in the archive of the entry rel (relative to dir, already
// checked by exportEntryName), or false for a folder entry written already.
// A folder keeps one new name for every entry under it.
func (n *exportNames) claim(rel string) (string, bool) {
	isDir := strings.HasSuffix(rel, "/")
	parts := strings.Split(strings.TrimSuffix(rel, "/"), "/")
	out := n.dir
	for i, seg := range parts {
		last := i == len(parts)-1
		key := strings.Join(parts[:i+1], "/")
		dir := !last || isDir
		if got, ok := n.dirs[key]; ok && dir {
			out += got + "/"
			continue
		}
		fold, ok := n.folders[out]
		if !ok {
			fold = newZipFolder()
			n.folders[out] = fold
		}
		got := fold.claim(seg, dir)
		if dir {
			n.dirs[key] = got
			out += got + "/"
		} else {
			out += got
		}
	}
	if isDir {
		if n.written[out] {
			return "", false
		}
		n.written[out] = true
	}
	return out, true
}

// exportEntryName is the name in the archive of the entry name of an
// addon's zip unpacked under dir, or false when the name is not a safe,
// relative one (it is left out). Pure.
func exportEntryName(dir, name string) (string, bool) {
	if name == "" || name == "/" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return "", false
	}
	full := dir + name
	clean := path.Clean(full)
	if strings.HasSuffix(full, "/") {
		clean += "/"
	}
	if clean != full || !strings.HasPrefix(clean, dir) || !zipPathSafe(full) {
		return "", false
	}
	return full, true
}

// fetchAddonExport makes the addon's export as the caller, through the
// core's in-process transport to a handler (addon.HandlerTransport: the
// answer streamed, a panic answered 500), with the caller's session in the
// request's context as serveAddon gives it (RequestUser). The answer waits
// in a spool file, so that an error is told in the manifest rather than
// cutting the archive. A part never fails the whole export.
func (s *Server) fetchAddonExport(ctx context.Context, p exportPart, lang string) fetchedPart {
	if p.Collection != nil {
		return s.fetchCollections(ctx, p, lang)
	}
	fp := fetchedPart{part: p, json: exportAddonJSON{ID: p.ID}}
	fail := func(code string) fetchedPart {
		if fp.file != nil {
			_ = fp.file.Close()
			fp.file = nil
		}
		fp.zip = nil
		fp.json.State, fp.json.Error, fp.json.Path, fp.json.Items = "error", code, "", 0
		return fp
	}
	var (
		h     http.Handler
		state = AddonAbsent
	)
	if s.addons != nil {
		h, state = s.addons.Route(p.ID)
	}
	switch {
	case state == AddonInError:
		return fail("addon_in_error")
	case state != AddonRunning || h == nil:
		fp.json.State = "not_added"
		return fp
	}
	prefix := "/api/v1/addons/" + p.ID
	asCaller := http.HandlerFunc(func(w http.ResponseWriter, in *http.Request) {
		// The caller's own context: its session, and the gate it entered
		// (#329), which ends this call with the request.
		h.ServeHTTP(w, in.WithContext(ctx))
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, prefix+"/export", nil)
	if err != nil {
		return fail("failed")
	}
	resp, err := addon.HandlerTransport(http.StripPrefix(prefix, asCaller)).RoundTrip(req)
	if err != nil {
		s.logger.WarnContext(ctx, "addon export", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return fail("failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fail("http_" + strconv.Itoa(resp.StatusCode))
	}
	// The spool file is on the disk of the data: it must keep the uploads'
	// margin free, as an upload or an addon's write does (DiskRoom), the
	// whole time it grows (copyToSpool), not only when it begins.
	if fp.file, err = s.SpoolFile(); err != nil {
		s.logger.WarnContext(ctx, "addon export spool", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return fail("failed")
	}
	fp.size, err = s.copyToSpool(fp.file, resp.Body, maxAddonExport+1)
	if errors.Is(err, ErrNoRoom) {
		s.logger.WarnContext(ctx, "addon export spool", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return fail("no_room")
	}
	switch {
	case err != nil:
		s.logger.WarnContext(ctx, "addon export", slog.String("addon", p.ID), slog.String("error", err.Error()))
		return fail("failed")
	case fp.size > maxAddonExport:
		return fail("too_large")
	}
	fp.json.State, fp.json.Path = "exported", p.Name
	if p.Item != "" {
		n, err := countICalItems(io.NewSectionReader(fp.file, 0, fp.size), p.Item)
		if err != nil {
			return fail("failed")
		}
		fp.json.Items = n
		return fp
	}
	zr, err := zip.NewReader(fp.file, fp.size)
	if err != nil || len(zr.File) > maxAddonExportEntries {
		return fail("invalid")
	}
	fp.zip = zr
	for _, f := range zr.File {
		if _, ok := exportEntryName(p.Name, f.Name); ok && strings.HasSuffix(strings.ToLower(f.Name), ".md") {
			fp.json.Items++
		}
	}
	return fp
}

// spoolChunk is how much of an addon's export is written between two checks
// of the disk. After a check, at most this much is written before the next.
var spoolChunk int64 = 64 << 20

// copyToSpool copies at most limit bytes of src to dst, keeping the uploads'
// margin free on the disk of the data (DiskRoom) the whole time: the margin
// before the first chunk, then room for the next whole chunk before each
// one, so that the file never grows past the margin (another writer taking
// the room in between is the one thing left). ErrNoRoom when it does not
// hold; the bytes written are returned all the same.
func (s *Server) copyToSpool(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	var total int64
	for total < limit {
		n := min(spoolChunk, limit-total)
		need := n
		if total == 0 {
			need = 0
		}
		if err := s.DiskRoom(need); err != nil {
			return total, err
		}
		w, err := io.CopyN(dst, src, n)
		total += w
		if errors.Is(err, io.EOF) {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// countICalItems counts the lines that are item (BEGIN:VEVENT, BEGIN:VTODO)
// in an iCalendar file.
func countICalItems(r io.Reader, item string) (int, error) {
	br := bufio.NewReader(r)
	n, start := 0, true
	for {
		line, prefix, err := br.ReadLine()
		if start && string(bytes.TrimSpace(line)) == item {
			n++
		}
		start = !prefix
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// exportPlan plans files/ for user: the live tree of their personal space,
// empty folders included, nothing from the trash, with the rules of a zip
// (planZip: the owner sees it all). hasSpace is false when the server gives
// no personal spaces (storage mode "mounted"): files/ is then empty.
func (s *Server) exportPlan(ctx context.Context, user store.User) (zipRoot, zipPlan, bool, error) {
	sp, err := s.q.GetPersonalSpace(ctx, sql.NullInt64{Int64: user.ID, Valid: true})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && sp.DeletedAt.Valid) {
		return zipRoot{}, zipPlan{}, false, nil
	}
	if err != nil {
		return zipRoot{}, zipPlan{}, false, fmt.Errorf("personal space of %d: %w", user.ID, err)
	}
	fa, err := accessFolder(ctx, s.q, user, sp.ID, "")
	if errors.Is(err, errNodeNotFound) {
		return zipRoot{}, zipPlan{}, false, nil
	}
	if err != nil {
		return zipRoot{}, zipPlan{}, false, err
	}
	j, err := s.zipJudge(ctx, fa.Person, sp)
	if err != nil {
		return zipRoot{}, zipPlan{}, false, err
	}
	root := zipRoot{Judge: j, Node: store.Node{IsDir: true, SpaceID: sp.ID}, Chain: fa.Chain, ACL: fa.ACL}
	if err := s.exportTree(ctx, sp, &root); err != nil {
		return zipRoot{}, zipPlan{}, false, err
	}
	var plan zipPlan
	if err := plan.walk(root, 0, "files/", defaultZipLimits); err != nil {
		return zipRoot{}, zipPlan{}, false, err
	}
	return root, plan, true, nil
}

// exportTree fills root.Below with the live nodes of the space sp, from its
// root down, as zipTree does under a folder: within one budget of rows
// (errZipTooLarge past it), going down only into the folders the caller may
// list.
func (s *Server) exportTree(ctx context.Context, sp store.Space, root *zipRoot) error {
	budget := defaultZipLimits.Entries + 1
	top, err := s.q.ListChildren(ctx, store.ListChildrenParams{SpaceID: sp.ID})
	if err != nil {
		return fmt.Errorf("top of space %d: %w", sp.ID, err)
	}
	type folder struct {
		id    string
		chain access.Chain
	}
	var queue []folder
	take := func(kids []store.Node, chain access.Chain) error {
		if budget -= len(kids); budget <= 0 {
			return errZipTooLarge
		}
		for _, k := range kids {
			root.Below = append(root.Below, k)
			if !k.IsDir {
				continue
			}
			own := append(access.Chain{root.ACL.node(k)}, chain...)
			if zipNodeOK(root.Judge, k, own) {
				queue = append(queue, folder{k.ID, own})
			}
		}
		return nil
	}
	if err := take(top, root.Chain); err != nil {
		return err
	}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := queue[0]
		queue = queue[1:]
		kids, err := s.q.ZipChildren(ctx, store.ZipChildrenParams{SpaceID: sp.ID, ParentID: nullID(f.id), Most: int64(budget)})
		if err != nil {
			return fmt.Errorf("children of %s: %w", f.id, err)
		}
		if err := take(kids, f.chain); err != nil {
			return err
		}
	}
	return nil
}
