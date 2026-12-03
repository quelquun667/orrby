package ntfsimport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addons/ntfsimport/mapping"
)

// sidBatch bounds the SIDs of one ResolveSIDs call (SQLite's variables).
const sidBatch = 500

// Handler serves, under /api/v1/addons/ntfsimport/, for an administrator
// signed in by a session:
//   - POST /preview?space=<id>[&replaceRoot=true]: the body is the script's
//     JSON file; the answer is the preview (previewJSON), with its
//     fingerprint. The root of the share replaces the entries of the space
//     root only with replaceRoot=true; it is shown in both cases;
//   - POST /apply?space=<id>&fingerprint=<f>[&replaceRoot=true]: the same
//     file and choice again; applies the preview, 409 rights_changed when
//     the rights changed since, 422 export_incomplete when the file is not
//     a complete walk of the share (mapping.Refusals), 422 blocked when two
//     paths name one folder or a Deny at the root cannot be expressed.
func (a *Addon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /preview", func(w http.ResponseWriter, r *http.Request) { a.serve(w, r, true) })
	mux.HandleFunc("POST /apply", func(w http.ResponseWriter, r *http.Request) { a.serve(w, r, false) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such route")
	})
	return mux
}

func (a *Addon) serve(w http.ResponseWriter, r *http.Request, dry bool) {
	h := a.running()
	if h == nil {
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the component is stopped")
		return
	}
	caller, ok := h.Caller(r.Context())
	switch {
	case !ok:
		writeError(w, http.StatusUnauthorized, "unauthenticated", "no session")
		return
	case !caller.IsAdmin || caller.ByToken:
		// An administrator by session only, never an API token (the
		// core's marker): the same rule as PUT /nodes/{id}/access.
		writeError(w, http.StatusForbidden, "forbidden", "administrators only")
		return
	}
	space, err := strconv.ParseInt(r.URL.Query().Get("space"), 10, 64)
	fingerprint := r.URL.Query().Get("fingerprint")
	replaceRoot := false
	if v := r.URL.Query().Get("replaceRoot"); v != "" {
		var perr error
		if replaceRoot, perr = strconv.ParseBool(v); perr != nil {
			err = perr
		}
	}
	if err != nil || space < 1 || (!dry && fingerprint == "") {
		writeError(w, http.StatusUnprocessableEntity, "validation", "space, fingerprint and replaceRoot must be valid")
		return
	}
	body := http.MaxBytesReader(w, r.Body, mapping.MaxBytes)
	export, err := mapping.Parse(body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the file is larger than 10 MB")
			return
		}
		writeError(w, http.StatusUnprocessableEntity, "invalid_file", err.Error())
		return
	}
	dir, err := h.Directory()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "directory_unavailable", "the directory layer is not available")
		return
	}
	out, status, err := run(r.Context(), dir, caller.ID, export, space, dry, fingerprint, replaceRoot)
	if err != nil {
		code := codeOf(status)
		switch {
		case errors.Is(err, errIncomplete):
			code = "export_incomplete"
		case errors.Is(err, errBlocked):
			code = "blocked"
		}
		writeError(w, status, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// run maps the export, then previews or applies it through the core.
func run(ctx context.Context, dir addon.Directory, by addon.UserID, export *mapping.Export, space int64,
	dry bool, fingerprint string, replaceRoot bool) (previewJSON, int, error) {
	if refusals := mapping.Refusals(export); !dry && len(refusals) > 0 {
		return previewJSON{}, http.StatusUnprocessableEntity, errIncomplete
	}
	var resolveErr error
	plan := mapping.Map(export, func(sids []string) map[string]mapping.Principal {
		out := map[string]mapping.Principal{}
		for chunk := range slices.Chunk(sids, sidBatch) {
			got, err := dir.ResolveSIDs(ctx, chunk)
			if err != nil {
				resolveErr = err
				return nil
			}
			for sid, p := range got {
				pt := access.User
				if p.Kind == "group" {
					pt = access.Group
				}
				out[sid] = mapping.Principal{Type: pt, ID: p.ID, Name: p.Name, Inactive: p.Inactive}
			}
		}
		return out
	})
	if resolveErr != nil {
		return previewJSON{}, http.StatusServiceUnavailable, resolveErr
	}
	imp := importOf(plan, space)
	imp.DryRun, imp.Fingerprint, imp.ReplaceRoot = dry, fingerprint, replaceRoot
	rep, err := dir.ApplyRights(ctx, by, imp)
	switch {
	case errors.Is(err, addon.ErrRightsChanged):
		return previewJSON{}, http.StatusConflict, errors.New("the rights changed since the preview: preview again")
	case errors.Is(err, addon.ErrRightsRefused):
		return previewJSON{}, http.StatusForbidden, err
	case errors.Is(err, addon.ErrRightsBlocked):
		return previewJSON{}, http.StatusUnprocessableEntity, errBlocked
	case errors.Is(err, addon.ErrRightsSpace), errors.Is(err, addon.ErrRightsInvalid):
		return previewJSON{}, http.StatusUnprocessableEntity, err
	case errors.Is(err, addon.ErrNoDirectory):
		return previewJSON{}, http.StatusServiceUnavailable, err
	case err != nil:
		return previewJSON{}, http.StatusInternalServerError, errors.New("the import failed")
	}
	return previewOf(export, plan, rep, replaceRoot), http.StatusOK, nil
}

// The refusals of apply, told apart by the web app by their code.
var (
	errIncomplete = errors.New("the file does not cover the whole share: run the script again " +
		"with an account that can read every folder of the share")
	errBlocked = errors.New("two paths of the file name one folder, or a Deny at the root of the share " +
		"cannot be imported: see the preview")
)

// importOf is what the core applies: each folder's resolved entries, the
// caps of its Deny rules, and why it is manual.
func importOf(plan mapping.Plan, space int64) addon.RightsImport {
	imp := addon.RightsImport{SpaceID: space}
	for _, f := range plan.Folders {
		rf := addon.RightsFolder{Path: f.Path, CutInheritance: f.CutInheritance, Entries: []addon.RightsEntry{},
			Manual: f.Manual}
		for _, e := range f.Entries {
			rf.Entries = append(rf.Entries, rightsEntry(e))
		}
		for _, c := range f.Caps {
			rf.Caps = append(rf.Caps, rightsEntry(c))
		}
		imp.Folders = append(imp.Folders, rf)
	}
	return imp
}

func rightsEntry(e mapping.Entry) addon.RightsEntry {
	kind := "user"
	if e.Principal.Type == access.Group {
		kind = "group"
	}
	return addon.RightsEntry{Principal: addon.Principal{Kind: kind, ID: e.Principal.ID, Name: e.Principal.Name},
		Level: e.Level}
}

// previewJSON is the answer of both routes (ImportPreview in the web app).
type previewJSON struct {
	Fingerprint string                `json:"fingerprint"`
	Root        string                `json:"root"`
	Folders     []folderJSON          `json:"folders"`
	Unknown     []unknownJSON         `json:"unknown"`
	Missing     []string              `json:"missing"`
	Errors      []mapping.ExportError `json:"errors"`
	FolderCount int                   `json:"folderCount"`
	EntryCount  int                   `json:"entryCount"`
	// Refusals: why the file cannot be applied (mapping.Refusals codes).
	Refusals []string `json:"refusals"`
	// Manual: the folders found that are locked, to set by hand.
	Manual []manualJSON `json:"manual"`
	// Conflicts: paths of the file that name one folder of the space.
	Conflicts [][]string `json:"conflicts"`
	// RootManual: a Deny at the root of the share blocks applying.
	RootManual bool `json:"rootManual"`
	// RootEmpty: the root of the share gives no entry, the space root is
	// left as it is although replaceRoot was asked.
	RootEmpty bool `json:"rootEmpty"`
	// Blocked: applying is refused (Refusals, Conflicts or RootManual).
	Blocked bool `json:"blocked"`
}

type manualJSON struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type folderJSON struct {
	Path  string `json:"path"`
	Found bool   `json:"found"`
	// Kept: the root of the share, shown but not applied (replaceRoot off).
	Kept           bool          `json:"kept"`
	CutInheritance bool          `json:"cutInheritance"`
	Entries        []entryJSON   `json:"entries"`
	Warnings       []warningJSON `json:"warnings"`
}

type entryJSON struct {
	Kind  string `json:"kind"`
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	SID   string `json:"sid"`
	Level string `json:"level"`
}

type warningJSON struct {
	Code   string `json:"code"`
	SID    string `json:"sid"`
	Name   string `json:"name"`
	Rights string `json:"rights"`
	Detail string `json:"detail"`
}

type unknownJSON struct {
	SID  string `json:"sid"`
	Name string `json:"name"`
	// Reason: unknown, local (an account of a machine), disabled or
	// missing (from the last sync).
	Reason  string   `json:"reason"`
	Folders []string `json:"folders"`
}

func previewOf(export *mapping.Export, plan mapping.Plan, rep addon.RightsReport, replaceRoot bool) previewJSON {
	out := previewJSON{Fingerprint: rep.Fingerprint, Root: export.Root, Folders: []folderJSON{},
		Unknown: []unknownJSON{}, Missing: rep.Missing, Errors: export.Errors,
		FolderCount: rep.Folders, EntryCount: rep.Entries}
	if out.Missing == nil {
		out.Missing = []string{}
	}
	if out.Errors == nil {
		out.Errors = []mapping.ExportError{}
	}
	out.Refusals = mapping.Refusals(export)
	out.Manual = []manualJSON{}
	for _, m := range rep.Manual {
		out.Manual = append(out.Manual, manualJSON{Path: m.Path, Reason: m.Reason})
	}
	out.Conflicts = rep.Conflicts
	if out.Conflicts == nil {
		out.Conflicts = [][]string{}
	}
	out.RootManual, out.RootEmpty = rep.RootManual, rep.RootEmpty
	out.Blocked = len(out.Refusals) > 0 || len(out.Conflicts) > 0 || out.RootManual
	for _, f := range plan.Folders {
		_, found := rep.Found[f.Path]
		fj := folderJSON{Path: f.Path, Found: found, Kept: found && f.Path == "" && !replaceRoot,
			CutInheritance: f.CutInheritance,
			Entries:        []entryJSON{}, Warnings: []warningJSON{}}
		for _, e := range f.Entries {
			kind := "user"
			if e.Principal.Type == access.Group {
				kind = "group"
			}
			fj.Entries = append(fj.Entries, entryJSON{Kind: kind, ID: e.Principal.ID, Name: e.Principal.Name,
				SID: e.SID, Level: e.Level.String()})
		}
		for _, w := range f.Warnings {
			rights := ""
			if w.Rights != 0 {
				rights = w.Rights.String()
			}
			fj.Warnings = append(fj.Warnings, warningJSON{Code: string(w.Code), SID: w.SID, Name: w.Name,
				Rights: rights, Detail: w.Detail})
		}
		out.Folders = append(out.Folders, fj)
	}
	for _, u := range plan.Unknown {
		out.Unknown = append(out.Unknown, unknownJSON{SID: u.SID, Name: u.Name, Reason: u.Reason, Folders: u.Folders})
	}
	return out
}

func codeOf(status int) string {
	switch status {
	case http.StatusConflict:
		return "rights_changed"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusUnprocessableEntity:
		return "validation"
	case http.StatusServiceUnavailable:
		return "directory_unavailable"
	}
	return "internal"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {

	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
