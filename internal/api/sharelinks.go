package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/inflight"
	"github.com/quelquun667/orrby/internal/secrets"
	"github.com/quelquun667/orrby/internal/sharing"
)

// Share links and drop links (v0.5, #245 and #246). The types, the field
// rules and the error codes are in web/src/lib/api/types.ts, section "v0.5:
// share links and drop links". The decisions are the pure functions of
// internal/sharing; this file and sharelinks_public.go only wire them.
//
// Storage (migration 00030):
//   - the token is 128 bits from crypto/rand, sent as 22 base64url
//     characters (the last segment of /s/{token}); the row keeps its SHA-256,
//     the lookup key (auth.HashSessionToken), and the token itself is kept
//     encrypted in the secret store under `link.<id>`, so that its owner can
//     copy it again (GET /links/{id}/url). A locked vault refuses a creation
//     and a copy (409 vault_locked); links already made keep working, since
//     the lookup needs the hash only;
//   - the password is hashed like an account's (argon2id, auth.HashPassword),
//     on the same busy limits (503 busy);
//   - the row keeps its creator, the node id (a move keeps the link), its
//     options, its counters and disabled_at.
//
// The link acts with its creator's rights, read again at every request
// through internal/access (resolveLink): a creator who loses write on the
// item, the permission "Create links", or their account makes the link
// `broken` at the next request, and getting them back brings it back.
//
// The permission "Create links" (owner's decision, 2026-11-22) is stored per
// principal in link_permissions; linkPermissionOf reads it for a person and
// sharing.CreateLinkPermission decides. A person's setting is read and
// changed on the Users page (GET /admin/users and PATCH /admin/users/{id},
// field linkPermission); the caller's own answer is GET /auth/me's
// canCreateLinks; the server's default is linkCreation of /admin/settings.
// There is no route for groups before the groups page of v0.6.
//
// The drop links' uploads and the list of the files they received are in
// drop.go (#246).

// linkHeaders sets the headers of every public answer of a link, before the
// handler runs, so that its errors carry them too: the token is in the
// address, so no referrer leaves the page; search engines never list it;
// nothing is kept in a cache. The page shell at /s/{token} gets them as well
// (router.go).
func linkHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// shareLinkRoutes registers the owner's routes of the links, behind a
// session (requireUser): their own links.
func (s *Server) shareLinkRoutes(r chi.Router) {
	r.Post("/links", s.createLink)
	r.Get("/links", s.listLinks)
	r.Patch("/links/{id}", s.updateLink)
	r.Post("/links/{id}/disable", s.disableLink)
	r.Get("/links/{id}/url", s.linkURL)
	r.Get("/links/{id}/received", s.linkReceived)
}

// publicLinkRoutes registers the visitor's routes, without a session:
// linkHeaders and requireLink first, and the storage for those that read
// or write content.
func (s *Server) publicLinkRoutes(r chi.Router) {
	r.Route("/public/{token}", func(r chi.Router) {
		r.Use(linkHeaders)
		r.Use(s.requireLink)
		r.Get("/", s.publicLink)
		r.Post("/password", s.publicLinkPassword)
		r.Get("/children", s.publicChildren)
		r.Group(func(r chi.Router) {
			r.Use(s.requireStorage)
			r.Get("/download", s.publicDownload)
			r.Get("/zip", s.publicZip)
			r.Get("/thumbnail", s.publicThumbnail)
			r.Get("/content", s.publicContent)
			r.Get("/related", s.publicRelated)
			// tus 1.0, as /upload (upload.go): POST creates, HEAD and
			// PATCH resume, DELETE gives up.
			r.Handle("/upload", http.HandlerFunc(s.publicUpload))
			r.Handle("/upload/*", http.HandlerFunc(s.publicUpload))
		})
	})
}

const (
	// linkTokenBytes is the token's randomness: 128 bits, 22 base64url
	// characters.
	linkTokenBytes = 16
	linkTokenLen   = 22
	// linksPage is the size of a page of GET /links and GET /admin/links.
	linksPage = 100
	// linkSecretPrefix names the token's entry in the secret store.
	linkSecretPrefix = "link."
)

var (
	errLinkNotFound = &apiError{status: http.StatusNotFound, code: "not_found", message: "No such link."}
	errLinkDisabled = &apiError{status: http.StatusConflict, code: "link_disabled",
		message: "This link is disabled: it cannot be changed or enabled again."}
	errLinkURLLost = &apiError{status: http.StatusConflict, code: "link_url_lost",
		message: "This link's address was forgotten when the secret store was reset. The link still works for those who have it; make a new one to copy its address."}
	errLinkNotAllowed = &apiError{status: http.StatusForbidden, code: "link_not_allowed",
		message: "You are not allowed to create links. Ask an administrator."}
	// errLinkOptionsLocked: the creator could no longer create this link
	// (sharing.MayEditLink, owner's decision, 2026-12-02).
	errLinkOptionsLocked = &apiError{status: http.StatusForbidden, code: "link_options_locked",
		message: "You can no longer share this item. You can still turn this link off."}
)

// newLinkToken returns a new token and its hash, the lookup key.
func newLinkToken() (token string, hash []byte, err error) {
	b := make([]byte, linkTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", nil, fmt.Errorf("read a link token: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, auth.HashSessionToken(token), nil
}

func linkSecretName(id int64) string { return linkSecretPrefix + strconv.FormatInt(id, 10) }

// ---- The permission "Create links" ----

// linkCreationDefaultOf is the server's default of the permission: the
// stored value, else the one the setup's audience gives.
func linkCreationDefaultOf(ctx context.Context, q *store.Queries) (sharing.Default, error) {
	read := func(key, def string) (string, error) {
		v, err := q.GetSetting(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			return def, nil
		}
		return v, err
	}
	audience, err := read("audience", "personal")
	if err != nil {
		return "", err
	}
	fallback := linkCreationEveryone
	if audience == "team" {
		fallback = linkCreationAllowedOnly
	}
	v, err := read(settingLinkCreation, fallback)
	if v != linkCreationEveryone && v != linkCreationAllowedOnly {
		v = fallback
	}
	return sharing.Default(v), err
}

// linkPermissionJSON is LinkPermission in web/src/lib/api/types.ts.
type linkPermissionJSON struct {
	Setting   sharing.Setting `json:"setting"`
	Effective bool            `json:"effective"`
	Source    sharing.Source  `json:"source"`
}

// linkPermissionOf reads the permission "Create links" of u: their own
// setting, their groups' and the server's default, decided by
// sharing.CreateLinkPermission.
func linkPermissionOf(ctx context.Context, q *store.Queries, u store.User) (linkPermissionJSON, error) {
	own := sharing.SettingDefault
	v, err := q.GetLinkPermission(ctx, store.GetLinkPermissionParams{PrincipalKind: "user", PrincipalID: u.ID})
	switch {
	case err == nil:
		own = sharing.Setting(v)
	case !errors.Is(err, sql.ErrNoRows):
		return linkPermissionJSON{}, fmt.Errorf("link permission of %d: %w", u.ID, err)
	}
	rows, err := q.GroupLinkPermissionsOf(ctx, u.ID)
	if err != nil {
		return linkPermissionJSON{}, fmt.Errorf("group link permissions of %d: %w", u.ID, err)
	}
	groups := make([]sharing.Setting, len(rows))
	for i, g := range rows {
		groups[i] = sharing.Setting(g)
	}
	def, err := linkCreationDefaultOf(ctx, q)
	if err != nil {
		return linkPermissionJSON{}, err
	}
	allowed, source := sharing.CreateLinkPermission(u.IsAdmin && !inflight.AdminWithdrawn(ctx), own, groups, def) // #352
	return linkPermissionJSON{Setting: own, Effective: allowed, Source: source}, nil
}

// setLinkPermission saves a person's own setting; SettingDefault removes it.
func setLinkPermission(ctx context.Context, q *store.Queries, userID int64, setting sharing.Setting) error {
	if setting == sharing.SettingDefault {
		return q.DeleteLinkPermission(ctx, store.DeleteLinkPermissionParams{PrincipalKind: "user", PrincipalID: userID})
	}
	return q.SetLinkPermission(ctx, store.SetLinkPermissionParams{PrincipalKind: "user", PrincipalID: userID, Setting: string(setting)})
}

// ---- A link now ----

// linkView is a link resolved at one request: its state and, while its
// item is live and the creator sees it, the creator's access to the item.
type linkView struct {
	row   store.ShareLink
	link  sharing.Link
	state sharing.State
	// creator is the zero User once the account is deleted.
	creator store.User
	// item is nil once the item is deleted for good.
	item *store.Node
	// access is the creator's access to the live item (zero otherwise).
	access nodeAccess
	// canCreateNow is sharing.CanCreateNow: the creator could create this
	// link again now, so its options may change (sharing.MayEditLink).
	canCreateNow bool
}

func toSharingLink(l store.ShareLink) sharing.Link {
	sl := sharing.Link{
		Kind: sharing.Kind(l.Kind), NodeID: l.NodeID, Disabled: l.DisabledAt.Valid,
		MaxDownloads: l.MaxDownloads.Int64, Downloads: l.Downloads,
		MaxFiles: l.MaxFiles.Int64, FilesReceived: l.FilesReceived, MaxFileBytes: l.MaxFileBytes.Int64,
	}
	if l.ExpiresAt.Valid {
		sl.ExpiresAt = time.Unix(l.ExpiresAt.Int64, 0)
	}
	return sl
}

// resolveLink reads the link's item and creator now, the creator's level on
// the item through internal/access and their permission "Create links", and
// decides the link's state (sharing.Usable).
func (s *Server) resolveLink(ctx context.Context, row store.ShareLink) (linkView, error) {
	return resolveLinkWith(ctx, s.q, s.now(), row)
}

// resolveLinkWith is resolveLink on the queries q at the time now.
func resolveLinkWith(ctx context.Context, q *store.Queries, now time.Time, row store.ShareLink) (linkView, error) {
	v := linkView{row: row, link: toSharingLink(row)}
	var item sharing.ItemState
	n, err := q.GetNode(ctx, row.NodeID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return v, fmt.Errorf("get node %s: %w", row.NodeID, err)
	default:
		v.item = &n
		item = sharing.ItemState{Exists: true, Trashed: n.DeletedAt.Valid}
	}
	var creator sharing.CreatorState
	u, err := q.GetUserByID(ctx, row.CreatedBy)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return v, fmt.Errorf("get user %d: %w", row.CreatedBy, err)
	default:
		// The creator's own token request sees the link without the
		// administrator flag; a visitor's request is nobody's (#276).
		u = RequestPerson(ctx, u)
		v.creator = u
		creator = sharing.CreatorState{Exists: true, Disabled: u.Disabled}
		perm, err := linkPermissionOf(ctx, q, u)
		if err != nil {
			return v, err
		}
		creator.MayCreateLinks = perm.Effective
		if item.Exists && !item.Trashed && !u.Disabled {
			na, err := accessNode(ctx, q, u, row.NodeID)
			switch {
			case errors.Is(err, errNodeNotFound):
			case err != nil:
				return v, err
			default:
				v.access, creator.Level = na, na.Level
			}
		}
	}
	v.state = sharing.Usable(v.link, item, creator, now)
	v.canCreateNow = sharing.CanCreateNow(v.link.Kind, creator, item, v.item != nil && v.item.IsDir)
	return v, nil
}

// ---- JSON ----

// linkItemJSON is LinkItem.
type linkItemJSON struct {
	ID       string  `json:"id"`
	SpaceID  int64   `json:"spaceId"`
	ParentID *string `json:"parentId"`
	Name     string  `json:"name"`
	IsDir    bool    `json:"isDir"`
	Size     int64   `json:"size"`
	Mime     string  `json:"mime"`
}

type linkUserJSON struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// shareLinkJSON is ShareLink.
type shareLinkJSON struct {
	ID             int64         `json:"id"`
	Kind           string        `json:"kind"`
	State          sharing.State `json:"state"`
	Item           *linkItemJSON `json:"item"`
	CreatedBy      linkUserJSON  `json:"createdBy"`
	CreatedAt      string        `json:"createdAt"`
	ExpiresAt      *string       `json:"expiresAt"`
	DisabledAt     *string       `json:"disabledAt"`
	HasPassword    bool          `json:"hasPassword"`
	MaxDownloads   *int64        `json:"maxDownloads"`
	Downloads      int64         `json:"downloads"`
	MaxFiles       *int64        `json:"maxFiles"`
	MaxFileBytes   *int64        `json:"maxFileBytes"`
	FilesReceived  int64         `json:"filesReceived"`
	LastReceivedAt *string       `json:"lastReceivedAt"`
	// OptionsLocked: its creator could no longer create it, so only turning
	// it off is allowed (sharing.MayEditLink).
	OptionsLocked bool `json:"optionsLocked"`
}

func nullTime(v sql.NullInt64) *string {
	if !v.Valid {
		return nil
	}
	t := isoTime(v.Int64)
	return &t
}

func nullInt(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

// linkJSON is the link of v; its item is shown when showItem.
func linkJSON(v linkView, showItem bool) shareLinkJSON {
	l := v.row
	j := shareLinkJSON{
		ID: l.ID, Kind: l.Kind, State: v.state,
		CreatedBy: linkUserJSON{ID: l.CreatedBy, Username: v.creator.Username},
		CreatedAt: isoTime(l.CreatedAt), ExpiresAt: nullTime(l.ExpiresAt), DisabledAt: nullTime(l.DisabledAt),
		HasPassword: l.PasswordHash.Valid, MaxDownloads: nullInt(l.MaxDownloads), Downloads: l.Downloads,
		MaxFiles: nullInt(l.MaxFiles), MaxFileBytes: nullInt(l.MaxFileBytes),
		FilesReceived: l.FilesReceived, LastReceivedAt: nullTime(l.LastReceivedAt),
		OptionsLocked: sharing.MayEditLink(v.canCreateNow, sharing.EditOptions) != nil,
	}
	if n := v.item; showItem && n != nil {
		j.Item = toLinkItem(*n)
	}
	return j
}

// toLinkItem is LinkItem of n.
func toLinkItem(n store.Node) *linkItemJSON {
	it := &linkItemJSON{ID: n.ID, SpaceID: n.SpaceID, Name: n.Name, IsDir: n.IsDir, Size: n.Size, Mime: n.Mime}
	if n.ParentID.Valid {
		p := n.ParentID.String
		it.ParentID = &p
	}
	return it
}

// ---- Requests ----

// jsonOpt is a field of a request that may be absent, null or a value.
type jsonOpt[T any] struct {
	Set   bool
	Value *T
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *jsonOpt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

func (o jsonOpt[T]) opt() sharing.Opt[T] { return sharing.Opt[T]{Set: o.Set, Value: o.Value} }

// linkOptionsJSON are the options of CreateLinkRequest and UpdateLinkRequest.
type linkOptionsJSON struct {
	ExpiresAt    jsonOpt[string] `json:"expiresAt"`
	Password     jsonOpt[string] `json:"password"`
	MaxDownloads jsonOpt[int64]  `json:"maxDownloads"`
	MaxFiles     jsonOpt[int64]  `json:"maxFiles"`
	MaxFileBytes jsonOpt[int64]  `json:"maxFileBytes"`
}

type createLinkRequest struct {
	Kind   string `json:"kind"`
	NodeID string `json:"nodeId"`
	linkOptionsJSON
}

// options reads the options and checks them for kind
// (sharing.ValidateOptions, a password with the links' rule); fields
// holds the errors.
func (o linkOptionsJSON) options(kind sharing.Kind, rule auth.PasswordRule, now time.Time) (sharing.Options, map[string]string) {
	opts := sharing.Options{
		Password: o.Password.opt(), MaxDownloads: o.MaxDownloads.opt(),
		MaxFiles: o.MaxFiles.opt(), MaxFileBytes: o.MaxFileBytes.opt(),
	}
	bad := false
	if o.ExpiresAt.Set {
		opts.ExpiresAt.Set = true
		if o.ExpiresAt.Value != nil {
			t, err := time.Parse(time.RFC3339, *o.ExpiresAt.Value)
			if err != nil {
				bad = true
			} else {
				opts.ExpiresAt.Value = &t
			}
		}
	}
	fields := sharing.ValidateOptions(kind, opts, rule, now)
	if bad {
		fields["expiresAt"] = auth.FieldInvalid
	}
	return opts, fields
}

// hashLinkPassword hashes the password of opts when one is given; "" when
// it is absent or null.
func (s *Server) hashLinkPassword(ctx context.Context, opts sharing.Options) (string, error) {
	if !opts.Password.Set || opts.Password.Value == nil {
		return "", nil
	}
	return s.hashPassword(ctx, *opts.Password.Value, s.params)
}

func nullable(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

// linkVaultOpen reports whether the secret store can keep a token now.
func (s *Server) linkVaultOpen() bool { return s.secrets != nil && !s.secrets.Locked() }

// linkURLOf is the address to copy: Orrby's address in effect + /s/<token>
// when there is one (#95), else the origin of the request.
func (s *Server) linkURLOf(r *http.Request, token string) string {
	base := strings.TrimRight(s.baseURL(), "/")
	if base == "" {
		scheme := "http"
		if isHTTPS(r, s.trusted) {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/s/" + token
}

// createLink is POST /links (CreateLinkRequest, 201 CreateLinkResponse).
func (s *Server) createLink(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	user := currentSession(r).user
	var req createLinkRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	perm, err := linkPermissionOf(ctx, s.q, user)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !perm.Effective {
		s.writeTxError(w, r, errLinkNotAllowed)
		return
	}
	kind := sharing.Kind(req.Kind)
	if !kind.Valid() {
		writeValidation(w, "Some fields are invalid.", map[string]string{"kind": auth.FieldInvalid})
		return
	}
	if req.NodeID == "" {
		writeValidation(w, "Some fields are invalid.", map[string]string{"nodeId": auth.FieldRequired})
		return
	}
	now := s.now()
	rules, err := passwordRules(ctx, s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	opts, fields := req.options(kind, rules.Links, now)
	item := sharing.Item{}
	na, err := accessNode(ctx, s.q, user, req.NodeID)
	switch {
	case errors.Is(err, errNodeNotFound):
		// A top-level item of the caller's trash is told apart; anything
		// else they may not see is not found.
		if _, terr := accessTrashItem(ctx, s.q, user, req.NodeID); terr != nil {
			s.writeTxError(w, r, terr)
			return
		}
		item.Trashed = true
	case err != nil:
		s.internalError(w, r, err)
		return
	default:
		item.IsDir = na.Node.IsDir
	}
	switch err := sharing.MayCreate(kind, na.Level, item); {
	case errors.Is(err, sharing.ErrForbidden):
		s.writeTxError(w, r, errForbidden)
		return
	case err != nil:
		fields["nodeId"] = auth.FieldInvalid
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	if !s.linkVaultOpen() {
		s.writeTxError(w, r, errVaultLocked)
		return
	}
	hash, err := s.hashLinkPassword(ctx, opts)
	if err != nil {
		s.hashFailed(w, r, err)
		return
	}
	token, tokenHash, err := newLinkToken()
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	expires := sql.NullInt64{Int64: now.Add(sharing.DefaultExpiry).Unix(), Valid: true}
	if opts.ExpiresAt.Set {
		expires = sql.NullInt64{}
		if t := opts.ExpiresAt.Value; t != nil {
			expires = sql.NullInt64{Int64: t.Unix(), Valid: true}
		}
	}
	var row store.ShareLink
	err = s.withSQLTx(ctx, func(tx *sql.Tx, q *store.Queries) error {
		var err error
		row, err = q.InsertShareLink(ctx, store.InsertShareLinkParams{
			Kind: string(kind), TokenHash: tokenHash, NodeID: req.NodeID, CreatedBy: user.ID, CreatedAt: now.Unix(),
			ExpiresAt: expires, PasswordHash: sql.NullString{String: hash, Valid: hash != ""},
			MaxDownloads: nullable(opts.MaxDownloads.Value), MaxFiles: nullable(opts.MaxFiles.Value),
			MaxFileBytes: nullable(opts.MaxFileBytes.Value),
		})
		if err != nil {
			return fmt.Errorf("insert a link: %w", err)
		}
		err = s.secrets.PutTx(ctx, tx, linkSecretName(row.ID), secrets.NewValue(token))
		if errors.Is(err, secrets.ErrLocked) {
			return errVaultLocked
		}
		if err != nil {
			return err
		}
		return s.auditLink(ctx, q, r, audit.LinkCreate, row) // #277
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	v, err := s.resolveLink(ctx, row)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"link": linkJSON(v, true), "url": s.linkURLOf(r, token)})
}

// linksQuery reads kind and cursor of GET /links and GET /admin/links.
func linksQuery(r *http.Request) (kind string, before int64, fields map[string]string) {
	fields = map[string]string{}
	kind = r.URL.Query().Get("kind")
	if kind != "" && !sharing.Kind(kind).Valid() {
		fields["kind"] = auth.FieldInvalid
	}
	if c := r.URL.Query().Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n <= 0 {
			fields["cursor"] = auth.FieldInvalid
		}
		before = n
	}
	return kind, before, fields
}

// writeLinks answers a page of links (LinksResponse); rows holds one more
// than a page when there is a next one. showItem says whether a link's item
// is shown.
func (s *Server) writeLinks(w http.ResponseWriter, r *http.Request, rows []store.ShareLink, showItem func(linkView) (bool, error)) {
	var cursor *string
	if len(rows) > linksPage {
		rows = rows[:linksPage]
		c := strconv.FormatInt(rows[len(rows)-1].ID, 10)
		cursor = &c
	}
	out := make([]shareLinkJSON, 0, len(rows))
	for _, row := range rows {
		v, err := s.resolveLink(r.Context(), row)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		show, err := showItem(v)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		out = append(out, linkJSON(v, show))
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": out, "cursor": cursor})
}

// listLinks is GET /links?kind=&node=&cursor= (LinksResponse): the caller's own.
func (s *Server) listLinks(w http.ResponseWriter, r *http.Request) {
	kind, before, fields := linksQuery(r)
	if len(fields) > 0 {
		writeValidation(w, "Some parameters are invalid.", fields)
		return
	}
	rows, err := s.q.ListShareLinksOf(r.Context(), store.ListShareLinksOfParams{
		CreatedBy: currentSession(r).user.ID, Kind: kind, NodeID: r.URL.Query().Get("node"),
		Before: before, Lim: linksPage + 1,
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeLinks(w, r, rows, s.itemShownTo(r.Context(), currentSession(r).user))
}

// itemShownTo decides, for each link listed to viewer (its creator or an
// administrator), whether its item is shown (sharing.ItemShown): only a
// live item viewer may see now, through internal/access.
func (s *Server) itemShownTo(ctx context.Context, viewer store.User) func(linkView) (bool, error) {
	return func(v linkView) (bool, error) {
		live := v.item != nil
		item := sharing.ItemState{Exists: live, Trashed: live && v.item.DeletedAt.Valid}
		sees := false
		if sharing.ItemShown(item, true) {
			_, err := accessNode(ctx, s.q, viewer, v.row.NodeID)
			switch {
			case errors.Is(err, errNodeNotFound):
			case err != nil:
				return false, err
			default:
				sees = true
			}
		}
		return sharing.ItemShown(item, sees), nil
	}
}

// ownLink reads the link {id} of the caller; another's is not found.
func (s *Server) ownLink(r *http.Request) (store.ShareLink, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		return store.ShareLink{}, errLinkNotFound
	}
	row, err := s.q.GetShareLink(r.Context(), id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.CreatedBy != currentSession(r).user.ID) {
		return store.ShareLink{}, errLinkNotFound
	}
	return row, err
}

// updateLink is PATCH /links/{id} (UpdateLinkRequest, ShareLink). In the
// transaction that writes, the creator's rights are read again
// (resolveLinkWith): one who could no longer create this link changes none
// of its options, 403 link_options_locked (sharing.MayEditLink, owner's
// decision, 2026-12-02); turning it off stays open (disableLink).
func (s *Server) updateLink(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	row, err := s.ownLink(r)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	var req linkOptionsJSON
	if !decodeJSON(w, r, &req) {
		return
	}
	if row.DisabledAt.Valid {
		s.writeTxError(w, r, errLinkDisabled)
		return
	}
	rules, err := passwordRules(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	opts, fields := req.options(sharing.Kind(row.Kind), rules.Links, s.now())
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	// Ahead of the hash, which is the costly part: a creator who could no
	// longer create this link gets the refusal without it. The check in the
	// transaction below stays the one that decides (the right is read again
	// there).
	early, err := s.resolveLink(ctx, row)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if sharing.MayEditLink(early.canCreateNow, sharing.EditOptions) != nil {
		s.writeTxError(w, r, errLinkOptionsLocked)
		return
	}
	hash, err := s.hashLinkPassword(ctx, opts)
	if err != nil {
		s.hashFailed(w, r, err)
		return
	}
	p := store.UpdateShareLinkOptionsParams{
		ID: row.ID, ExpiresAt: row.ExpiresAt, PasswordHash: row.PasswordHash,
		MaxDownloads: row.MaxDownloads, MaxFiles: row.MaxFiles, MaxFileBytes: row.MaxFileBytes,
	}
	if opts.ExpiresAt.Set {
		p.ExpiresAt = sql.NullInt64{}
		if t := opts.ExpiresAt.Value; t != nil {
			p.ExpiresAt = sql.NullInt64{Int64: t.Unix(), Valid: true}
		}
	}
	if opts.Password.Set {
		// A new password ends the cookies of the old one (linkCookieOK).
		p.PasswordHash = sql.NullString{String: hash, Valid: hash != ""}
	}
	if opts.MaxDownloads.Set {
		p.MaxDownloads = nullable(opts.MaxDownloads.Value)
	}
	if opts.MaxFiles.Set {
		p.MaxFiles = nullable(opts.MaxFiles.Value)
	}
	if opts.MaxFileBytes.Set {
		p.MaxFileBytes = nullable(opts.MaxFileBytes.Value)
	}
	err = s.withTx(ctx, func(q *store.Queries) error {
		cur, err := q.GetShareLink(ctx, row.ID)
		if err != nil {
			return err
		}
		if cur.DisabledAt.Valid {
			return errLinkDisabled
		}
		fresh, err := resolveLinkWith(ctx, q, s.now(), cur)
		if err != nil {
			return err
		}
		if sharing.MayEditLink(fresh.canCreateNow, sharing.EditOptions) != nil {
			return errLinkOptionsLocked
		}
		if err := q.UpdateShareLinkOptions(ctx, p); err != nil {
			return err
		}
		return s.auditLink(ctx, q, r, audit.LinkUpdate, cur) // #277
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	if row, err = s.q.GetShareLink(ctx, row.ID); err != nil {
		s.internalError(w, r, err)
		return
	}
	v, err := s.resolveLink(ctx, row)
	var show bool
	if err == nil {
		show, err = s.itemShownTo(ctx, currentSession(r).user)(v)
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, linkJSON(v, show))
}

// disableLink is POST /links/{id}/disable (204): for good. Always open to
// the owner, even one who lost the right to create the link
// (sharing.MayEditLink with TurnOff).
func (s *Server) disableLink(w http.ResponseWriter, r *http.Request) {
	row, err := s.ownLink(r)
	if err == nil {
		// Turning off never depends on the right to create the link: the
		// decision is MayEditLink's, asked as if the right were lost.
		if sharing.MayEditLink(false, sharing.TurnOff) != nil {
			err = errLinkOptionsLocked
		}
	}
	if err == nil {
		_, err = s.disableLinkRow(r.Context(), r, row.ID)
	}
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// disableLinkRow disables the link id for good and forgets its token (the
// secret "link.<id>"), in one transaction: a disabled link keeps no address
// in the vault. It returns how many rows it disabled (0: no such link).
func (s *Server) disableLinkRow(ctx context.Context, r *http.Request, id int64) (n int64, err error) {
	err = s.withTx(ctx, func(q *store.Queries) error {
		var err error
		if n, err = q.DisableShareLink(ctx, store.DisableShareLinkParams{ID: id, Now: sql.NullInt64{Int64: s.now().Unix(), Valid: true}}); err != nil || n == 0 {
			return err
		}
		// Works on a locked vault too: a delete needs no key.
		if _, err = q.DeleteSecret(ctx, linkSecretName(id)); err != nil {
			return err
		}
		row, err := q.GetShareLink(ctx, id) // #277
		if err != nil {
			return err
		}
		return s.auditLink(ctx, q, r, audit.LinkDisable, row)
	})
	return n, err
}

// linkURL is GET /links/{id}/url (LinkUrlResponse): the owner only.
func (s *Server) linkURL(w http.ResponseWriter, r *http.Request) {
	row, err := s.ownLink(r)
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	// A disabled link keeps no address: it is told as such, whatever the vault.
	if row.DisabledAt.Valid {
		s.writeTxError(w, r, errLinkDisabled)
		return
	}
	if !s.linkVaultOpen() {
		s.writeTxError(w, r, errVaultLocked)
		return
	}
	token, err := s.secrets.Get(r.Context(), linkSecretName(row.ID))
	switch {
	case errors.Is(err, secrets.ErrLocked):
		s.writeTxError(w, r, errVaultLocked)
		return
	case errors.Is(err, secrets.ErrNotFound):
		// A vault reset forgets every token: the link still works, but its
		// address can no longer be read back.
		s.writeTxError(w, r, errLinkURLLost)
		return
	case err != nil:
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": s.linkURLOf(r, token.Reveal())})
}

// adminListLinks is GET /admin/links?kind=&cursor= (LinksResponse): every
// account's. A link's item is shown only when the administrator may see it.
func (s *Server) adminListLinks(w http.ResponseWriter, r *http.Request) {
	kind, before, fields := linksQuery(r)
	if len(fields) > 0 {
		writeValidation(w, "Some parameters are invalid.", fields)
		return
	}
	rows, err := s.q.ListAllShareLinks(r.Context(), store.ListAllShareLinksParams{Kind: kind, Before: before, Lim: linksPage + 1})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.writeLinks(w, r, rows, s.itemShownTo(r.Context(), currentSession(r).user))
}

// adminDisableLink is POST /admin/links/{id}/disable (204).
func (s *Server) adminDisableLink(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	var n int64
	if err == nil {
		n, err = s.disableLinkRow(r.Context(), r, id)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
	}
	if err != nil || n == 0 {
		s.writeTxError(w, r, errLinkNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- The explorer's mark ----

// markShared sets Shared on the nodes user made a link to that works now
// (resolveLinkWith, sharing.Active): not disabled, expired or at its limit,
// the item out of the trash, and user still holding write on it and the
// permission "Create links".
func markShared(ctx context.Context, q *store.Queries, user int64, now time.Time, nodes []*nodeJSON) error {
	if len(nodes) == 0 {
		return nil
	}
	ids := make([]string, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	set := map[string]bool{}
	for start := 0; start < len(ids); start += linksBatch {
		rows, err := q.SharedAmong(ctx, store.SharedAmongParams{
			UserID: user, Now: sql.NullInt64{Int64: now.Unix(), Valid: true}, Ids: ids[start:min(start+linksBatch, len(ids))],
		})
		if err != nil {
			return fmt.Errorf("links of %d: %w", user, err)
		}
		for _, row := range rows {
			if set[row.NodeID] {
				continue
			}
			// The mark is for a link a visitor can use now: the creator still
			// holds write on a live item and the permission (sharing.Usable).
			v, err := resolveLinkWith(ctx, q, now, row)
			if err != nil {
				return err
			}
			set[row.NodeID] = v.state == sharing.Active
		}
	}
	for _, n := range nodes {
		n.Shared = set[n.ID]
	}
	return nil
}

// markNodes sets the caller's own marks on the nodes of a listing: starred
// (markFavorites) and shared by a link that works (markShared).
func markNodes(ctx context.Context, q *store.Queries, user int64, nodes []*nodeJSON) error {
	if err := markFavorites(ctx, q, user, nodes); err != nil {
		return err
	}
	return markShared(ctx, q, user, time.Now(), nodes)
}
