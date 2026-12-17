package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"

	"github.com/quelquun667/orrby/internal/api"
)

// Admin is what the socket serves: the registry's Catalog and ApplyChanges
// (the same calls as the page), with the states of the page.
type Admin interface {
	// List is every addon of this build, as the page lists it.
	List(ctx context.Context) ([]api.AddonRow, error)
	// Apply is the registry's ApplyChanges, then the list as it left it.
	Apply(ctx context.Context, actor string, changes []api.AddonChange) ([]api.AddonRow, error)
	// Configurable tells whether id is an addon of this build, and whether
	// it takes settings.
	Configurable(id string) (known, configurable bool)
}

// Impacter is the Admin that answers OpImpact: the registry's Impact, as
// the page's removal dialog asks it.
type Impacter interface {
	Impact(ctx context.Context, id string) (api.AddonImpact, error)
}

// TwoFactorResetter is the Admin that answers OpTwoFactorReset: the API
// server's ResetTwoFactor (api.ErrUserNotFound, api.ErrTwoFactorOff).
type TwoFactorResetter interface {
	ResetTwoFactor(ctx context.Context, actor, username string) error
}

// PasswordResetter is the Admin that answers OpPasswordReset: the API
// server's ResetPassword (api.ErrUserNotFound, api.ErrNotLocal,
// api.ErrUserDisabled).
type PasswordResetter interface {
	ResetPassword(ctx context.Context, actor, username string, enable bool) (pw string, enabled bool, err error)
}

// SecretsResetter is the Admin that answers OpSecretsReset: the API
// server's ResetSecrets.
type SecretsResetter interface {
	ResetSecrets(ctx context.Context, actor string) (string, error)
}

// SecretsKeeper is the Admin that answers OpSecretsReset with the files
// key's checks (R8): the API server's ResetSecretsKeeping. recovery is
// Request.RecoveryKey, "" without.
type SecretsKeeper interface {
	ResetSecretsKeeping(ctx context.Context, actor, recovery string) (string, error)
}

// SyncRenewer is the Admin that answers OpSyncRenew: the API server's
// RenewSyncGeneration.
type SyncRenewer interface {
	RenewSyncGeneration(ctx context.Context, actor string) error
}

// AddressResetter is the Admin that answers OpAddressReset: the API
// server's ResetBaseURL, and ORRBY_BASE_URL (env, "" when unset).
type AddressResetter interface {
	ResetAddress(ctx context.Context) (old, env string, err error)
}

const (
	// maxRequest bounds a request (the settings of --config included).
	maxRequest = 1 << 20
	// readWait bounds the wait for the request once connected, and
	// writeWait the write of the answer.
	readWait  = 10 * time.Second
	writeWait = 10 * time.Second
	// closeWait bounds the wait, on Close, for the commands being served.
	closeWait = 30 * time.Second
)

// Options are what Start needs.
type Options struct {
	// Path is the socket (SocketPath of the data directory).
	Path   string
	Admin  Admin
	Logger *slog.Logger
	// Lang is the instance's language, sent with each answer.
	Lang string

	// selfUID replaces the server's uid when set (tests: a caller of the
	// test's uid is then another uid).
	selfUID *uint32
}

// Server serves the socket until Close.
type Server struct {
	o    Options
	self uint32
	ln   *net.UnixListener
	// ctx ends on Close; the changes being applied keep running (the
	// registry bounds them), only the waits end.
	ctx    context.Context
	cancel context.CancelFunc
	// longCtx ends as Close starts: a backup (OpBackup) stops then, where
	// the other commands are waited for.
	longCtx    context.Context
	longCancel context.CancelFunc
	// one: one command at a time; a second one is refused at once.
	one       sync.Mutex
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// Start creates the socket (see listen) and serves it in the background.
func Start(o Options) (*Server, error) {
	ln, err := listen(o.Path)
	if err != nil {
		return nil, err
	}
	self := uint32(os.Geteuid()) //nolint:gosec // a uid is never negative
	if o.selfUID != nil {
		self = *o.selfUID
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{o: o, self: self, ln: ln, ctx: ctx, cancel: cancel}
	s.longCtx, s.longCancel = context.WithCancel(ctx)
	s.wg.Add(1)
	go s.accept()
	return s, nil
}

// Close stops accepting, waits (up to closeWait) for the commands being
// served, and removes the socket file.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.longCancel()
		_ = s.ln.Close()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(closeWait):
			s.o.Logger.Warn("control socket: a command is still being served at shutdown")
		}
		s.cancel()
		if err := os.Remove(s.o.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.o.Logger.Warn("control socket: remove it", "path", s.o.Path, "error", err.Error())
		}
	})
}

func (s *Server) accept() {
	defer s.wg.Done()
	for {
		c, err := s.ln.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				s.o.Logger.Error("control socket: accept", "error", err.Error())
			}
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { _ = c.Close() }()
			s.serve(c)
		}()
	}
}

// serve answers one connection: the caller's uid first, then one request.
func (s *Server) serve(c *net.UnixConn) {
	uid, err := peerUID(c)
	if err != nil {
		s.o.Logger.Error("control socket: read the caller's uid", "error", err.Error())
		return
	}
	if !allowed(uid, s.self) {
		s.o.Logger.Warn("control socket: command refused", "uid", uid)
		s.answer(c, Response{Error: &Error{Code: CodeForbidden, UID: &uid,
			Message: fmt.Sprintf("uid %d may not use this socket: run the command as the user Orrby runs as, or as root", uid)}})
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(readWait))
	var req Request
	dec := json.NewDecoder(io.LimitReader(c, maxRequest))
	if err := dec.Decode(&req); err != nil {
		s.answer(c, Response{Error: &Error{Code: CodeBadRequest, Message: "unreadable request: " + err.Error()}})
		return
	}
	if req.V != Version {
		s.answer(c, Response{Error: &Error{Code: CodeBadVersion,
			Message: fmt.Sprintf("this command speaks version %d, the running Orrby version %d: use the orrby of the running version", req.V, Version)}})
		return
	}
	if req.Op == OpBackup {
		s.serveBackup(c, fmt.Sprintf("local socket uid=%d", uid), req)
		return
	}
	if !s.one.TryLock() {
		s.answer(c, Response{Error: &Error{Code: CodeBusy,
			Message: "another orrby command is running: try again when it is done"}})
		return
	}
	// Released before the answer is written: a script that runs the next
	// command as soon as this one answers must not find it busy.
	resp := func() Response {
		defer s.one.Unlock()
		return s.do(fmt.Sprintf("local socket uid=%d", uid), req)
	}()
	s.answer(c, resp)
}

// do runs one request.
func (s *Server) do(actor string, req Request) Response {
	// The client hanging up does not stop a change half way; Close does
	// not either (the registry bounds its steps).
	ctx := context.WithoutCancel(s.ctx)
	var changes []api.AddonChange
	switch req.Op {
	case OpList:
		rows, err := s.o.Admin.List(ctx)
		if err != nil {
			s.o.Logger.Error("control socket: list", "by", actor, "error", err.Error())
			return Response{Error: &Error{Code: CodeInternal, Message: "listing the components failed (see the server log)"}}
		}
		return Response{Addons: rows}
	case OpImpact:
		imp, ok := s.o.Admin.(Impacter)
		if !ok {
			// Nothing to count with: said as the dialog says an addon whose
			// counts failed; the erase itself is still the registry's.
			from, at := s.fromList(ctx, req.ID)
			return Response{Impact: &api.AddonImpact{ID: req.ID, Counts: []api.AddonImpactCount{},
				Warnings: []string{"addons_impact_warning_uncounted"}}, From: from, AddedAt: at}
		}
		res, err := imp.Impact(ctx, req.ID)
		if err != nil {
			s.o.Logger.Warn("control socket: impact", "by", actor, "addon", req.ID, "error", err.Error())
			return Response{Error: changeError(err)}
		}
		from, at := res.From, res.AddedAt
		if from == "" {
			from, at = s.fromList(ctx, req.ID)
		}
		return Response{Impact: &res, From: from, NoData: res.NoData, AddedAt: at}
	case OpTwoFactorReset:
		return s.resetTwoFactor(ctx, actor, req)
	case OpPasswordReset, OpSecretsReset, OpSyncRenew, OpAddressReset:
		return s.resetAccess(ctx, actor, req)
	case OpStorageStatus, OpStorageCancel:
		return s.storageOp(ctx, actor, req)
	case OpFilesKeyExport, OpFilesKeyImport:
		return s.filesKeyOp(ctx, actor, req)
	case OpInstall:
		if len(req.Config) > 0 {
			if e := s.checkConfig(req); e != nil {
				s.o.Logger.Warn("addon change refused", "by", actor, "error", e.Message)
				return Response{Error: e}
			}
		}
		changes = []api.AddonChange{{ID: req.ID, Action: "add"}}
	case OpUninstall:
		ch := api.AddonChange{ID: req.ID, Action: "remove"}
		if req.Erase {
			data, confirm := "erase", req.Confirm
			ch.Data, ch.ConfirmName = &data, &confirm
			if req.From != "" {
				from := req.From
				ch.From = &from
			}
			if req.AddedAt != "" {
				at := req.AddedAt
				ch.AddedAt = &at
			}
		}
		changes = []api.AddonChange{ch}
	default:
		return Response{Error: &Error{Code: CodeBadRequest, Message: fmt.Sprintf("unknown op %q", req.Op)}}
	}
	if (req.Erase || req.Confirm != "") && (req.Op != OpUninstall || !req.Erase) {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "erase goes with uninstall only, and confirm with erase only"}}
	}
	if (req.From != "" || req.AddedAt != "") && !req.Erase {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "from and addedAt go with erase only"}}
	}
	rows, err := s.o.Admin.Apply(ctx, actor, changes)
	if err != nil {
		return Response{Error: changeError(err)}
	}
	return Response{Addons: rows}
}

// resetTwoFactor answers OpTwoFactorReset.
func (s *Server) resetTwoFactor(ctx context.Context, actor string, req Request) Response {
	rs, ok := s.o.Admin.(TwoFactorResetter)
	if !ok || req.User == "" || req.ID != "" || req.Erase || req.Confirm != "" || len(req.Config) > 0 {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "2fa_reset takes a user only"}}
	}
	err := rs.ResetTwoFactor(ctx, actor, req.User)
	switch {
	case err == nil:
		return Response{}
	case errors.Is(err, api.ErrUserNotFound):
		return Response{Error: &Error{Code: CodeUserNotFound, Message: fmt.Sprintf("no user %q", req.User)}}
	case errors.Is(err, api.ErrTwoFactorOff):
		return Response{Error: &Error{Code: CodeTwoFactorOff, Message: fmt.Sprintf("two-step sign-in is off for %q", req.User)}}
	default:
		s.o.Logger.Error("control socket: 2fa reset", "by", actor, "error", err.Error())
		return Response{Error: &Error{Code: CodeInternal, Message: "the reset failed (see the server log)"}}
	}
}

// resetAccess answers OpPasswordReset, OpSecretsReset, OpSyncRenew and
// OpAddressReset.
func (s *Server) resetAccess(ctx context.Context, actor string, req Request) Response {
	if req.ID != "" || req.Erase || req.Confirm != "" || len(req.Config) > 0 ||
		(req.Op == OpPasswordReset) != (req.User != "") || (req.RecoveryKey != "" && req.Op != OpSecretsReset) {
		return Response{Error: &Error{Code: CodeBadRequest, Message: req.Op + " takes a user only, or nothing"}}
	}
	if req.Op == OpAddressReset {
		rs, ok := s.o.Admin.(AddressResetter)
		if !ok {
			return Response{Error: &Error{Code: CodeBadRequest, Message: "address reset is not available"}}
		}
		old, env, err := rs.ResetAddress(ctx)
		if err != nil {
			s.o.Logger.Error("control socket: address reset", "by", actor, "error", err.Error())
			return Response{Error: &Error{Code: CodeInternal, Message: "the reset failed, nothing was changed (see the server log)"}}
		}
		s.o.Logger.Info("control socket: address reset", "by", actor, "old", old)
		return Response{Old: old, Env: env}
	}
	if req.Op == OpSyncRenew {
		rs, ok := s.o.Admin.(SyncRenewer)
		if !ok {
			return Response{Error: &Error{Code: CodeBadRequest, Message: "sync renew is not available"}}
		}
		if err := rs.RenewSyncGeneration(ctx, actor); err != nil {
			s.o.Logger.Error("control socket: sync renew", "by", actor, "error", err.Error())
			return Response{Error: &Error{Code: CodeInternal, Message: "the renewal failed (see the server log)"}}
		}
		return Response{}
	}
	if req.Op == OpSecretsReset {
		var backup string
		var err error
		if rk, ok := s.o.Admin.(SecretsKeeper); ok {
			backup, err = rk.ResetSecretsKeeping(ctx, actor, req.RecoveryKey)
		} else if rs, ok := s.o.Admin.(SecretsResetter); ok && req.RecoveryKey == "" {
			backup, err = rs.ResetSecrets(ctx, actor)
		} else {
			return Response{Error: &Error{Code: CodeBadRequest, Message: "secrets reset is not available"}}
		}
		if e := filesKeyError(err); e != nil {
			return Response{Error: e}
		}
		if errors.Is(err, api.ErrStorageMoveRunning) {
			return Response{Error: &Error{Code: CodeStorageMoveRunning,
				Message: "a storage move is running, or an old S3 storage is kept: nothing was erased"}}
		}
		if err != nil {
			s.o.Logger.Error("control socket: secrets reset", "by", actor, "error", err.Error())
			return Response{Error: &Error{Code: CodeInternal, Message: "the reset failed (see the server log)"}, Backup: backup}
		}
		return Response{Backup: backup, KeyKept: req.RecoveryKey != ""}
	}
	rs, ok := s.o.Admin.(PasswordResetter)
	if !ok {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "password reset is not available"}}
	}
	pw, enabled, err := rs.ResetPassword(ctx, actor, req.User, req.Enable)
	switch {
	case err == nil:
		return Response{Password: pw, Enabled: enabled}
	case errors.Is(err, api.ErrUserNotFound):
		return Response{Error: &Error{Code: CodeUserNotFound, Message: fmt.Sprintf("no user %q", req.User)}}
	case errors.Is(err, api.ErrNotLocal):
		return Response{Error: &Error{Code: CodeNotLocal, Message: fmt.Sprintf("%q is not a local account", req.User)}}
	case errors.Is(err, api.ErrUserDisabled):
		return Response{Error: &Error{Code: CodeUserDisabled, Message: fmt.Sprintf("%q was disabled by an administrator", req.User)}}
	default:
		s.o.Logger.Error("control socket: password reset", "by", actor, "error", err.Error())
		return Response{Error: &Error{Code: CodeInternal, Message: "the reset failed (see the server log)"}}
	}
}

// checkConfig refuses settings for an addon that takes none, and for now
// for every addon: the core stores no settings yet (none of v0.2 has any).
func (s *Server) checkConfig(req Request) *Error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(req.Config, &obj); err != nil || obj == nil {
		return &Error{Code: CodeBadRequest, Message: "the settings are not a JSON object"}
	}
	known, configurable := s.o.Admin.Configurable(req.ID)
	switch {
	case !known:
		return &Error{Code: CodeNotFound, Message: fmt.Sprintf("no component %q in this build", req.ID)}
	case !configurable:
		return &Error{Code: CodeNotConfigurable, Message: fmt.Sprintf("%s has no settings: run the command without --config. Nothing was changed.", req.ID)}
	default:
		return &Error{Code: CodeConfigUnsupported, Message: fmt.Sprintf("settings of %s cannot be given by the command yet. Nothing was changed.", req.ID)}
	}
}

// fromList is the addon's state as api.AddonChange.From names it, and its
// added_at, read from the list, for an Admin that does not count (no
// Impacter); "" when the list fails, and the registry then refuses the
// erase.
func (s *Server) fromList(ctx context.Context, id string) (from, addedAt string) {
	rows, err := s.o.Admin.List(ctx)
	if err != nil {
		return "", ""
	}
	for _, r := range rows {
		if r.ID == id {
			if r.State == "" || r.State == "removed" {
				return api.AddonFromRemoved, r.AddedAt
			}
			return api.AddonFromAdded, r.AddedAt
		}
	}
	return "", ""
}

// changeError turns an error of ApplyChanges into the answer's.
func changeError(err error) *Error {
	var failed *api.AddonChangeFailed
	switch {
	case errors.Is(err, api.ErrAddonInvalid):
		return &Error{Code: CodeInvalid, Message: err.Error()}
	case errors.Is(err, api.ErrAddonNotFound):
		return &Error{Code: CodeNotFound, Message: err.Error()}
	case errors.Is(err, api.ErrAddonConfirmMismatch):
		return &Error{Code: CodeConfirmMismatch, Message: "Type the component's name to erase its data. Nothing was changed."}
	case errors.Is(err, api.ErrAddonBusy):
		return &Error{Code: CodeAddonBusy, Message: "Another change of the components is running. Try again when it is done."}
	case errors.Is(err, api.ErrAddonNoData):
		return &Error{Code: CodeNoData, Message: "There is no data of this component to erase. Nothing was changed."}
	case errors.Is(err, api.ErrAddonChanged):
		return &Error{Code: CodeChanged, Message: "The component was added or removed since its data was counted. Nothing was changed."}
	case errors.Is(err, api.ErrAddonUnknownTables):
		return &Error{Code: CodeUnknownTables, Message: "The database holds tables named like this component's that it does not own. Nothing was changed or erased."}
	case errors.As(err, &failed):
		return &Error{Code: CodeChangeFailed, Message: failed.Message(),
			Failed: failed.Failed, Done: failed.Done, NotRun: failed.NotRun, Backup: failed.Backup}
	default:
		return &Error{Code: CodeInternal, Message: "the change failed (see the server log)"}
	}
}

func (s *Server) answer(c *net.UnixConn, r Response) {
	r.V, r.Lang = Version, s.o.Lang
	_ = c.SetWriteDeadline(time.Now().Add(writeWait))
	//nolint:gosec // G117: Password is the temporary one of `orrby admin reset-password`, for the local socket only
	if err := json.NewEncoder(c).Encode(r); err != nil {
		s.o.Logger.Warn("control socket: answer", "error", err.Error())
	}
}
