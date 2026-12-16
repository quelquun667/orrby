package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"golang.org/x/text/unicode/norm"

	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/preview"
	"github.com/quelquun667/orrby/internal/sharing"
)

// The files next to a glTF model: a .gltf names its buffers and textures
// by URIs relative to itself, and the 3D view fetches them through these
// routes. An OBJ takes the same routes for its .mtl file (the colours of its
// materials, #56). Every refusal answers as a file that does not exist: an answer
// never tells that a folder is there but not visible.

const (
	// relatedMaxSegments is the most segments of the path of a file next
	// to a model: the model's folder and three folders below (owner's
	// decision, 2026-12-05: exports often keep textures in a subfolder).
	relatedMaxSegments = 4
	// relatedMaxPath is the longest path, in bytes.
	relatedMaxPath = 1024
	// relatedMtlMaxBytes is the biggest .mtl file an OBJ reads, the limit
	// of the viewer (1 MiB): a bigger one answers as a file that does not
	// exist. It applies to the OBJ only; a glTF keeps its own rule.
	relatedMtlMaxBytes = 1024 * 1024
)

// relatedMtl reports whether segs name what an OBJ may read: one file of the
// OBJ's own folder whose name ends in ".mtl", in any case (the rule of the
// viewer, mtlName).
func relatedMtl(segs []string) bool {
	return len(segs) == 1 && strings.HasSuffix(strings.ToLower(segs[0]), ".mtl")
}

// relatedPath splits the path of a file next to a model into its segments:
// 1 to relatedMaxSegments of them, separated by "/", none empty, "." or
// "..", and no "\", ":" or NUL anywhere; ok is false for anything else.
// It only goes down from the model's folder.
func relatedPath(p string) (segs []string, ok bool) {
	if p == "" || len(p) > relatedMaxPath || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\:\x00") {
		return nil, false
	}
	segs = strings.Split(p, "/")
	if len(segs) > relatedMaxSegments {
		return nil, false
	}
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return nil, false
		}
	}
	return segs, true
}

// relatedAllowed decides whether a visitor of the share link may fetch the
// files next to a model: only with the model's download ticket, which
// fetching the model (/content) gave. A file next to it is never counted
// itself, so without the ticket it is refused: it would otherwise read
// any file of the link without counting a download.
func relatedAllowed(link sharing.Link, modelTicket bool) bool {
	return link.Kind == sharing.Share &&
		!sharing.CountsDownload(link, sharing.DownloadRequest{Kind: sharing.Preview, Ticket: modelTicket})
}

// findRelated walks segs down from the folder of the model, one name at a
// time (as sent, then composed and decomposed, as the lookup by name of
// /entries): every folder on the way live, the last a live file. It reads
// no rights: the caller checks them on the node found. errNodeNotFound
// when something is missing.
func (s *Server) findRelated(ctx context.Context, model store.Node, segs []string) (string, error) {
	parent := model.ParentID
	for i, name := range segs {
		n, err := s.childNamed(ctx, model.SpaceID, parent, name)
		if err != nil {
			return "", err
		}
		last := i == len(segs)-1
		if n.IsDir == last {
			return "", errNodeNotFound
		}
		parent = nullID(n.ID)
	}
	return parent.String, nil
}

// childNamed is the live child name of parent in the space: the name as
// sent first, then its composed and decomposed forms.
func (s *Server) childNamed(ctx context.Context, spaceID int64, parent sql.NullString, name string) (store.Node, error) {
	seen := map[string]bool{}
	for _, n := range []string{name, norm.NFC.String(name), norm.NFD.String(name)} {
		if seen[n] {
			continue
		}
		seen[n] = true
		rows, err := s.q.ChildByName(ctx, store.ChildByNameParams{SpaceID: spaceID, ParentID: parent, Name: n})
		if err != nil {
			return store.Node{}, fmt.Errorf("find %q: %w", n, err)
		}
		for _, r := range rows {
			if !r.DeletedAt.Valid {
				return r, nil
			}
		}
	}
	return store.Node{}, errNodeNotFound
}

// related resolves the file at path next to model, a file already checked
// for the caller: model must be a .gltf (or an .obj, for its .mtl only: one
// file of its own folder, at most relatedMtlMaxBytes), and the file found passes see,
// the caller's own resolution of a node (rights, hidden folders, hidden
// names), and checkPreview.
func (s *Server) related(ctx context.Context, model nodeAccess, path string, see func(id string) (nodeAccess, error)) (nodeAccess, error) {
	if model.Node.Mime != preview.GLTF && model.Node.Mime != preview.OBJ {
		return nodeAccess{}, errNodeNotFound
	}
	segs, ok := relatedPath(path)
	if !ok {
		return nodeAccess{}, errNodeNotFound
	}
	obj := model.Node.Mime == preview.OBJ
	if obj && !relatedMtl(segs) {
		return nodeAccess{}, errNodeNotFound
	}
	id, err := s.findRelated(ctx, model.Node, segs)
	if err != nil {
		return nodeAccess{}, err
	}
	na, err := see(id)
	if err == nil {
		err = checkPreview(na)
	}
	if err == nil && obj && na.Node.Size > relatedMtlMaxBytes {
		err = errNodeNotFound
	}
	return na, err
}

// nodeRelated is GET /nodes/{id}/related?path=: the file at path next to
// the glTF model {id} (for an OBJ, its .mtl of the same folder, 1 MiB at
// most), served as /nodes/{id}/content serves it, with the caller's rights
// on that file. Any refusal is 404 not_found.
func (s *Server) nodeRelated(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := currentSession(r).user
	model, err := accessNode(ctx, s.q, u, chi.URLParam(r, "id"))
	if err == nil {
		err = checkPreview(model)
	}
	var na nodeAccess
	if err == nil {
		na, err = s.related(ctx, model, r.URL.Query().Get("path"), func(id string) (nodeAccess, error) {
			na, err := accessNode(ctx, s.q, u, id)
			if err != nil {
				return nodeAccess{}, err
			}
			// A name a mounted space does not show is not there, as in
			// its listing.
			if shown, err := s.nameShownAlong(ctx, na); err != nil || !shown {
				if err == nil {
					err = errNodeNotFound
				}
				return nodeAccess{}, err
			}
			return na, nil
		})
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	s.serveContent(w, r, na, "", nil)
}

// publicRelated is GET /public/{token}/related?node=&path=: the file at
// path next to the glTF model node=, for a visitor of a share link. The
// model is resolved as /content resolves it (password, expiry, a disabled
// link: requireLink and publicFile), the file found must be in the link
// (visitorNode: a link to one file covers no other), and the visitor must
// hold the model's download ticket (relatedAllowed). Nothing is counted.
func (s *Server) publicRelated(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := linkOf(r)
	model, err := s.publicFile(r)
	if err == nil && !relatedAllowed(v.link, s.ticketOK(r, v, model.Node.ID)) {
		err = errLinkUnavailable
	}
	var na nodeAccess
	if err == nil {
		na, err = s.related(ctx, model, r.URL.Query().Get("path"), func(id string) (nodeAccess, error) {
			na, _, err := s.visitorNode(ctx, v, id)
			return na, err
		})
	}
	if err != nil {
		s.publicError(w, r, err)
		return
	}
	s.serveContent(w, r, na, "no-store", nil)
}
