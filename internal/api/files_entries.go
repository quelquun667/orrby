package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/go-chi/chi/v5"
	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
)

// maxEntriesPage is the most entries one page of GET .../entries returns.
const maxEntriesPage = 1000

// entriesResponse is a page of a folder's entries: next is the name to ask
// the following page after, "" on the last page.
type entriesResponse struct {
	Children []nodeJSON `json:"children"`
	Next     string     `json:"next"`
}

// listRootEntries and listFolderEntries answer GET /spaces/{id}/entries and
// GET /nodes/{id}/entries: the lean reading of a folder that the drive
// (WebDAV, #279) uses instead of .../children, which counts each child's
// own children, marks favorites and links, and lists a folder whole.
//
//   - ?name=N gives the entry named N, or none: a path resolved name by
//     name without listing each folder.
//   - otherwise, a page of at most ?limit= (1000) entries by name, after
//     ?after=.
//
// The same rules as .../children: below read on the folder, a folder
// addressed by id is unknown and a space refused; hidden entries are left
// out (visibleChildren). childCount is not counted.
func (s *Server) listRootEntries(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	s.listEntries(w, r, id, "")
}

func (s *Server) listFolderEntries(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	n, err := s.q.GetNode(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) {
		s.writeTxError(w, r, errNodeNotFound)
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.listEntries(w, r, n.SpaceID, id)
}

func (s *Server) listEntries(w http.ResponseWriter, r *http.Request, spaceID int64, folderID string) {
	ctx := r.Context()
	q := r.URL.Query()
	limit := int64(maxEntriesPage)
	if v := q.Get("limit"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "bad_request", "limit must be a positive number.")
			return
		}
		limit = min(n, maxEntriesPage)
	}
	name, byName := q.Get("name"), q.Has("name")
	fa, err := accessFolder(ctx, s.q, currentSession(r).user, spaceID, folderID)
	if err == nil && !access.Allows(fa.Level, access.List) {
		err = errForbidden
		if folderID != "" {
			err = errNodeNotFound
		}
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if isMounted(fa.Space) && (byName || q.Get("after") == "") {
		// As .../children: a folder changed on the disk is scanned first.
		s.refreshListing(ctx, fa)
	}
	var rows []store.Node
	next := ""
	if byName {
		// The name as sent, composed and decomposed: a name on a mounted
		// disk may be stored in either form.
		seen := map[string]bool{}
		for _, n := range []string{name, norm.NFC.String(name), norm.NFD.String(name)} {
			if seen[n] {
				continue
			}
			seen[n] = true
			got, err := s.q.ChildByName(ctx, store.ChildByNameParams{SpaceID: spaceID, ParentID: nullID(folderID), Name: n})
			if err != nil {
				s.internalError(w, r, fmt.Errorf("find %q in %q: %w", n, folderID, err))
				return
			}
			rows = append(rows, got...)
		}
	} else {
		rows, err = s.q.ChildrenPage(ctx, store.ChildrenPageParams{SpaceID: spaceID, ParentID: nullID(folderID), After: q.Get("after"), Most: limit})
		if err != nil {
			s.internalError(w, r, fmt.Errorf("list a page of %q: %w", folderID, err))
			return
		}
		if int64(len(rows)) == limit {
			next = rows[len(rows)-1].Name
		}
	}
	shown := visibleChildren(fa.Person, fa.Space, fa.Chain, rows, fa.ACL)
	out := entriesResponse{Children: make([]nodeJSON, len(shown)), Next: next}
	for i, n := range shown {
		out.Children[i] = toNodeJSON(n, 0)
		out.Children[i].ChildCount = nil
	}
	writeJSON(w, http.StatusOK, out)
}

// spoolDirName is the folder of the upload folder where the drive keeps a
// PUT sent in chunks until its end (SpoolFile).
const spoolDirName = "spool"

// SpoolFile opens a new file in the upload folder, on the disk of the data
// that the uploads' room check measures (DiskRoom), never in os.TempDir: a
// PUT sent in chunks waits there for its end (WebDAV, #279). The file is
// removed at once, so that it is gone with its last handle, even if Orrby
// stops.
func (s *Server) SpoolFile() (*os.File, error) {
	if s.uploadDir == "" {
		return nil, errors.New("no upload folder configured")
	}
	dir := filepath.Join(s.uploadDir, spoolDirName)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create the spool folder: %w", err)
	}
	f, err := os.CreateTemp(dir, "put-*")
	if err != nil {
		return nil, fmt.Errorf("create a spool file: %w", err)
	}
	_ = os.Remove(f.Name())
	return f, nil
}
