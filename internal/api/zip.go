package api

// POST /zip and GET /zip/{token} (issue #230): several files and folders
// as one zip, written while it is sent, with no temporary file. What goes
// in it is planZip's decision (zip_plan.go); this file reads the database
// for it, keeps the plan under a token (zip_ticket.go), then streams it.

import (
	"archive/zip"
	"cmp"
	"compress/flate"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/access"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/serverzone"
	"github.com/quelquun667/orrby/internal/storage"
)

const (
	// maxZips is how many zips are made at once, and maxZipsPerUser how many
	// of them one account makes: each holds a core to deflate and a
	// connection for as long as it is sent, and its plan up to 50,000 nodes.
	maxZips        = 4
	maxZipsPerUser = 2
)

// zipSlotWait is how long a zip, or its plan, waits for a slot; tests
// lower it.
var zipSlotWait = 2 * time.Second

// zipSlot waits zipSlotWait at most for a slot of the account and one of
// the server (takeSlot); without one, it answers 503 busy and returns false.
func (s *Server) zipSlot(w http.ResponseWriter, r *http.Request) (release func(), ok bool) {
	ctx, cancel := context.WithTimeout(r.Context(), zipSlotWait)
	defer cancel()
	release, err := takeSlot(ctx, &s.zipUsers, s.zipSlots, maxZipsPerUser, currentSession(r).user.ID)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "busy", "Too many zips are being made right now. Try again in a few seconds.")
		return nil, false
	}
	return release, true
}

// zipRequest is the body of POST /zip (ZipRequest in
// web/src/lib/api/types.ts): the selection, 1 to maxZipIDs ids.
type zipRequest struct {
	IDs []string `json:"ids"`
}

// zipPlanJSON answers POST /zip (ZipPlan in web/src/lib/api/types.ts):
// what GET /zip/{token} will send, and the token to follow.
type zipPlanJSON struct {
	Name    string `json:"name"`
	Files   int    `json:"files"`
	Folders int    `json:"folders"`
	Bytes   int64  `json:"bytes"`
	Token   string `json:"token"`
}

// zipPrepare plans the zip of the selection in the body and keeps the plan
// for zipTicketLife under a token, or says why it is refused (the same
// errors GET /zip/{token} would give, but a link cannot show one, so the
// web app asks first). The ids travel in the body: 1,000 of them would make
// an address longer than a proxy takes.
func (s *Server) zipPrepare(w http.ResponseWriter, r *http.Request) {
	var req zipRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	release, ok := s.zipSlot(w, r)
	if !ok {
		return
	}
	roots, plan, err := s.zipPlanFor(r.Context(), currentSession(r).user, req.IDs)
	release()
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// The trees were read to make the plan; sending needs only each root's
	// judge (openZipEntry), so the ticket does not keep them twice.
	for i := range roots {
		roots[i].Below = nil
	}
	sess := currentSession(r)
	token, err := s.zipTickets.put(&zipTicket{
		user: sess.user.ID, session: sess.tokenHash, roots: roots, plan: plan, made: s.now(),
	})
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeError(w, http.StatusServiceUnavailable, "busy", "Too many zips are being made right now. Try again in a few seconds.")
		return
	}
	s.zipTickets.arm(s.now)
	writeJSON(w, http.StatusOK, zipPlanJSON{
		Name: zipName(plan, s.now().In(serverzone.Current()).Format(time.DateOnly)), Files: plan.Files,
		Folders: len(plan.Entries) - plan.Files, Bytes: plan.Bytes, Token: token,
	})
}

// zipDownload streams the zip planned by POST /zip under {token}: once,
// within zipTicketLife, for the session that asked; anything else is not
// found. The plan is the one judged then; while the zip is sent, the
// folder of each file is read again (zipRights) and a file trashed,
// deleted or moved meanwhile is left out when its turn comes. Once the
// first byte is sent an error cannot be answered: the connection is cut,
// so the browser shows a failed download rather than a short zip.
func (s *Server) zipDownload(w http.ResponseWriter, r *http.Request) {
	sess := currentSession(r)
	if sess == nil {
		// A link without a session tells nothing, not even that a login
		// would help.
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
		return
	}
	// The ticket is taken first: a token that is not (or no longer) one is
	// 404 whatever the slots, not a 503 that tells nothing true.
	token := chi.URLParam(r, "token")
	t, ok := s.zipTickets.take(token, sess.user.ID, sess.tokenHash, s.now())
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
		return
	}
	release, ok := s.zipSlot(w, r)
	if !ok {
		// The ticket stays: the same link may be followed again.
		s.zipTickets.restore(token, t, s.now())
		return
	}
	// Given back when the zip ends, sent, failed or cut (the panic below
	// runs it too).
	defer release()
	s.streamZip(w, r, currentSession(r).user, t.roots, t.plan, nil)
}

// streamZip sends the zip of plan for user: the rights of each file's
// folder are read again on its turn (zipRights). vet, when set, runs on
// every entry, folders included, before it is begun: errZipSkip leaves it
// out, any other error cuts the zip (a link's zip, linkZipVet). Once the
// first byte is sent an error cannot be answered: the connection is cut.
func (s *Server) streamZip(w http.ResponseWriter, r *http.Request, user store.User, roots []zipRoot, plan zipPlan,
	vet func(context.Context, zipEntry) error) {
	ctx := r.Context()
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", contentDisposition(zipName(plan, s.now().In(serverzone.Current()).Format(time.DateOnly))))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	start := time.Now()
	rights := zipRights{s: s, user: user}
	var vetEntry func(zipEntry) error
	if vet != nil {
		vetEntry = func(e zipEntry) error { return vet(ctx, e) }
	}
	err := writeZipVetted(ctx, w, plan.Entries, vetEntry, func(e zipEntry) (io.ReadCloser, error) {
		if ok, err := rights.canList(ctx, e.Node); err != nil || !ok {
			return nil, cmp.Or(err, errZipSkip)
		}
		return s.openZipEntry(ctx, roots[e.Root], e.Node)
	}, func(e zipEntry) {
		// Each entry moves the deadline on: a minute without progress cuts
		// the zip, however many small files it holds, within the cap.
		at := zipEntryDeadline(start, time.Now(), e.Node.Size)
		if err := rc.SetWriteDeadline(at); err != nil && !errors.Is(err, http.ErrNotSupported) {
			s.logger.WarnContext(ctx, "extend the zip deadline", slog.String("error", err.Error()))
		}
	})
	if err != nil {
		if ctx.Err() != nil {
			s.logger.InfoContext(ctx, "zip stopped: the connection is gone")
		} else {
			s.logger.WarnContext(ctx, "zip stopped", slog.String("error", err.Error()))
		}
		panic(http.ErrAbortHandler)
	}
}

// zipIdle is how long a zip may go without progress (an entry begun)
// before its writes fail; tests lower it.
var zipIdle = time.Minute

// zipEntryDeadline is when the entry of size bytes begun at now must be
// written by, for a zip that started at start: zipIdle plus the time to send
// it at minDownloadRate, never past a week and a minute after start, the cap
// of downloadDeadline.
func zipEntryDeadline(start, now time.Time, size int64) time.Time {
	at := downloadDeadline(now, max(size, 0)).Add(zipIdle - time.Minute)
	if most := downloadDeadline(start, math.MaxInt64); at.After(most) {
		return most
	}
	return at
}

// zipRights reads again, while a zip is sent, whether the caller may still
// list the folder a file is in: once per folder every zipRightsFor at most.
type zipRights struct {
	s    *Server
	user store.User
	seen map[string]zipRight
}

type zipRight struct {
	ok bool
	at time.Time
}

// zipRightsFor is how long one answer of zipRights holds.
const zipRightsFor = 30 * time.Second

// canList reports whether the caller may still list the folder n is in (its
// space root when n is at the top).
func (z *zipRights) canList(ctx context.Context, n store.Node) (bool, error) {
	now := z.s.now()
	if got, ok := z.seen[n.ParentID.String]; ok && now.Sub(got.at) < zipRightsFor && !now.Before(got.at) {
		return got.ok, nil
	}
	fa, err := accessFolder(ctx, z.s.q, z.user, n.SpaceID, n.ParentID.String)
	if err != nil && !errors.Is(err, errNodeNotFound) {
		return false, err
	}
	ok := err == nil && access.Allows(fa.Level, access.List)
	if z.seen == nil {
		z.seen = map[string]zipRight{}
	}
	z.seen[n.ParentID.String] = zipRight{ok: ok, at: now}
	return ok, nil
}

// zipSpace is what holds for every item of one space.
type zipSpace struct {
	judge recentJudge
	acl   aclIndex
}

// zipPlanFor resolves the selection ids (1 to maxZipIDs) for user and plans its zip. An id the caller may not see, or that is not
// live, is left out as if it had not been sent.
//
// The selection is read once whatever it names: an id sent twice, or inside
// another selected folder, is resolved but its tree not read again, and the
// trees of all the items share one budget of defaultZipLimits.Entries+1 rows
// (zipTree), so 1,000 times one large folder costs what the folder does.
func (s *Server) zipPlanFor(ctx context.Context, user store.User, ids []string) ([]zipRoot, zipPlan, error) {
	if len(ids) == 0 || len(ids) > maxZipIDs {
		return nil, zipPlan{}, errZipIDs
	}
	spaces := map[int64]zipSpace{}
	roots := make([]zipRoot, 0, len(ids))
	rootSpace := make([]store.Space, 0, len(ids))
	sent := map[string]bool{}
	for _, id := range ids {
		if sent[id] {
			continue
		}
		sent[id] = true
		na, err := accessNode(ctx, s.q, user, id)
		if errors.Is(err, errNodeNotFound) {
			continue
		}
		if err != nil {
			return nil, zipPlan{}, err
		}
		sp := na.Parent.Space
		zs, ok := spaces[sp.ID]
		if !ok {
			j, err := s.zipJudge(ctx, na.Parent.Person, sp)
			if err != nil {
				return nil, zipPlan{}, err
			}
			zs = zipSpace{judge: j, acl: na.Parent.ACL}
			spaces[sp.ID] = zs
		}
		root := zipRoot{Judge: zs.judge, Node: na.Node, Chain: na.Chain, ACL: zs.acl}
		for _, a := range na.Parent.Path {
			root.Ancestors = append(root.Ancestors, a.ID)
		}
		roots = append(roots, root)
		rootSpace = append(rootSpace, sp)
	}
	budget := defaultZipLimits.Entries + 1
	for i := range roots {
		rt := &roots[i]
		if !rt.Node.IsDir || slices.ContainsFunc(rt.Ancestors, func(id string) bool { return sent[id] }) {
			continue
		}
		if err := s.zipTree(ctx, rootSpace[i], rt, &budget); err != nil {
			return nil, zipPlan{}, err
		}
	}
	plan, err := planZip(roots, defaultZipLimits)
	return roots, plan, err
}

// zipTree fills root.Below with the live nodes under the folder root.Node,
// folder by folder, going down only into the folders the caller may list
// and see (zipNodeOK): what is under a hidden folder is never read, so its
// size shows in no answer time. Each row read, hidden ones included, takes
// one of *budget; at none left the zip is too large (errZipTooLarge). In a
// mounted space each folder is scanned again first, as a listing would
// (refreshListing), so the zip holds what is on the disk now.
func (s *Server) zipTree(ctx context.Context, sp store.Space, root *zipRoot, budget *int) error {
	if !zipNodeOK(root.Judge, root.Node, root.Chain) || !visibleAlong(root.Judge.Person, root.Judge.Space, root.Chain) {
		return nil
	}
	type folder struct {
		node  store.Node
		chain access.Chain
	}
	queue := []folder{{root.Node, root.Chain}}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		f := queue[0]
		queue = queue[1:]
		if root.Judge.Mounted {
			s.refreshListing(ctx, folderAccess{Space: sp, Folder: &f.node})
		}
		kids, err := s.q.ZipChildren(ctx, store.ZipChildrenParams{SpaceID: sp.ID, ParentID: nullID(f.node.ID), Most: int64(*budget)})
		if err != nil {
			return fmt.Errorf("children of %s: %w", f.node.ID, err)
		}
		if *budget -= len(kids); *budget <= 0 {
			return errZipTooLarge
		}
		for _, k := range kids {
			root.Below = append(root.Below, k)
			if !k.IsDir {
				continue
			}
			own := append(access.Chain{root.ACL.node(k)}, f.chain...)
			if zipNodeOK(root.Judge, k, own) {
				queue = append(queue, folder{k, own})
			}
		}
	}
	return nil
}

// zipJudge is what holds for every item of sp for person p.
func (s *Server) zipJudge(ctx context.Context, p access.Person, sp store.Space) (recentJudge, error) {
	j := recentJudge{Person: p, Space: spaceRules(sp), Mounted: isMounted(sp)}
	if !j.Mounted {
		return j, nil
	}
	_, err := s.openMount(sp.ID)
	j.Available = err == nil
	// No mounts row yet: hidden names are not shown, the default.
	m, err := s.q.GetMount(ctx, sp.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return j, fmt.Errorf("get the mounts row of %d: %w", sp.ID, err)
	}
	j.ShowHidden = err == nil && m.ShowHidden
	return j, nil
}

// errZipSkip leaves one file out of a zip being sent: it went away since
// the zip started.
var errZipSkip = errors.New("zip: file gone")

// openZipEntry opens the file n of the zip, read again first: a file
// trashed, deleted for good or moved since the zip started is left out
// (errZipSkip), and so is one whose blob or disk file is missing. Any other
// error is returned: the zip is cut.
func (s *Server) openZipEntry(ctx context.Context, root zipRoot, n store.Node) (io.ReadCloser, error) {
	cur, err := s.q.GetNode(ctx, n.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errZipSkip
	}
	if err != nil {
		return nil, fmt.Errorf("get node %s: %w", n.ID, err)
	}
	if cur.DeletedAt.Valid || cur.ParentID != n.ParentID || cur.SpaceID != n.SpaceID {
		return nil, errZipSkip
	}
	if root.Judge.Mounted {
		ms, err := s.openMount(cur.SpaceID)
		if err != nil {
			return nil, fmt.Errorf("open the mount of %d: %w", cur.SpaceID, err)
		}
		obj, err := ms.Open(ctx, nodeRef(cur))
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, storage.ErrNotFound) {
			s.logger.WarnContext(ctx, "zip: mounted file gone", slog.String("node", cur.ID))
			return nil, errZipSkip
		}
		if err != nil {
			// Any other error (a disk that went away, a permission) cuts the
			// zip, as for a blob: a short zip would look whole.
			return nil, fmt.Errorf("open mounted file %s: %w", cur.ID, err)
		}
		return obj, nil
	}
	if !cur.ObjectKey.Valid {
		return nil, errZipSkip
	}
	obj, err := s.storage.Open(ctx, cur.ObjectKey.String)
	if errors.Is(err, storage.ErrNotFound) {
		s.logger.ErrorContext(ctx, "blob missing", slog.String("node", cur.ID), slog.String("key", cur.ObjectKey.String))
		return nil, errZipSkip
	}
	if err != nil {
		return nil, fmt.Errorf("open blob of %s: %w", cur.ID, err)
	}
	return obj, nil
}

// writeZip writes entries as a zip to w; open opens a file's content
// (errZipSkip leaves it out), and each, when not nil, is called before each
// entry is begun. It stops at once when ctx ends. Sizes over
// 4 GB get ZIP64 records (archive/zip adds them); names carry the UTF-8
// flag when they are not ASCII.
func writeZip(ctx context.Context, w io.Writer, entries []zipEntry, open func(zipEntry) (io.ReadCloser, error), each func(zipEntry)) error {
	return writeZipVetted(ctx, w, entries, nil, open, each)
}

// writeZipVetted is writeZip where vet, when not nil, judges every entry,
// a folder's too, before it is begun: errZipSkip leaves it out, any other
// error stops the zip.
func writeZipVetted(ctx context.Context, w io.Writer, entries []zipEntry, vet func(zipEntry) error,
	open func(zipEntry) (io.ReadCloser, error), each func(zipEntry)) error {
	zw := newZipWriter(w)
	if err := writeZipEntries(ctx, zw, entries, vet, open, each); err != nil {
		return err
	}
	return zw.Close()
}

// newZipWriter is a zip writer to w with the zips' deflate (fastDeflate).
func newZipWriter(w io.Writer) *zip.Writer {
	zw := zip.NewWriter(w)
	zw.RegisterCompressor(zip.Deflate, fastDeflate)
	return zw
}

// writeZipEntries is writeZipVetted on a zip writer the caller closes: the
// account's archive (account_export.go) adds its own entries after these.
func writeZipEntries(ctx context.Context, zw *zip.Writer, entries []zipEntry, vet func(zipEntry) error,
	open func(zipEntry) (io.ReadCloser, error), each func(zipEntry)) error {
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !zipPathSafe(e.Path) {
			return fmt.Errorf("zip: unsafe path %q", e.Path)
		}
		if vet != nil {
			if err := vet(e); errors.Is(err, errZipSkip) {
				continue
			} else if err != nil {
				return err
			}
		}
		if each != nil {
			each(e)
		}
		fh := &zip.FileHeader{Name: e.Path, Method: zip.Store, Modified: zipTime(e.Node.UpdatedAt)}
		if e.Node.IsDir {
			if _, err := zw.CreateHeader(fh); err != nil {
				return err
			}
			continue
		}
		src, err := open(e)
		if errors.Is(err, errZipSkip) {
			continue
		}
		if err != nil {
			return err
		}
		if !zipStored(e.Node.Name) {
			fh.Method = zip.Deflate
		}
		dst, err := zw.CreateHeader(fh)
		if err == nil {
			_, err = io.Copy(dst, ctxReader{ctx: ctx, r: src})
		}
		_ = src.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// zipTime is the time written for a node changed at unix: in UTC, so the
// MS-DOS time of the entry is the same whatever the server's zone (unzip
// tools show it as it is; the extended timestamp beside it says UTC), and
// within what the two fields hold: from 1980-01-01, the MS-DOS epoch (0, a
// time never set, gave 2098), to 2106-02-07, the last of a 32-bit unix time.
func zipTime(unix int64) time.Time {
	return time.Unix(min(max(unix, zipEpoch.Unix()), math.MaxUint32), 0).UTC()
}

var zipEpoch = time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC)

// ctxReader stops reading once ctx ends: a dropped connection stops a
// large file at the next 32 KiB.
type ctxReader struct {
	ctx context.Context //nolint:containedctx // one read loop
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// deflaters keeps the deflate writers of the zips being sent: a zip of many
// small files would otherwise allocate one per file.
var deflaters = sync.Pool{New: func() any {
	w, _ := flate.NewWriter(io.Discard, flate.BestSpeed) // a valid level: never fails
	return w
}}

// fastDeflate is the zips' deflate: the fastest level, the server's CPU
// mattering more than a few percent of size.
func fastDeflate(out io.Writer) (io.WriteCloser, error) {
	fw, _ := deflaters.Get().(*flate.Writer)
	fw.Reset(out)
	return &pooledDeflate{fw}, nil
}

type pooledDeflate struct{ fw *flate.Writer }

func (p *pooledDeflate) Write(b []byte) (int, error) { return p.fw.Write(b) }

func (p *pooledDeflate) Close() error {
	err := p.fw.Close()
	deflaters.Put(p.fw)
	p.fw = nil
	return err
}
