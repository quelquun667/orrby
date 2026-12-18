package app

import (
	"context"
	"errors"
	"log/slog"

	"github.com/quelquun667/orrby/internal/addonhost"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/control"
	"github.com/quelquun667/orrby/internal/serverbackup"
)

// The optional calls of the control socket that this Orrby serves. The
// socket finds them by a type assertion and answers "not available" when
// one is missing, so a method lost here would turn a command off without a
// failing test: `orrby admin reset-password` and `orrby secrets reset`
// answered so from 0.7.0 until 1.0, while the tests of the control package
// passed with their own fake. A method removed now fails the build.
var (
	_ control.Impacter          = controlAdmin{}
	_ control.TwoFactorResetter = controlAdmin{}
	_ control.PasswordResetter  = controlAdmin{}
	_ control.SecretsResetter   = controlAdmin{}
	_ control.SecretsKeeper     = controlAdmin{}
	_ control.FilesKeyAdmin     = controlAdmin{}
	_ control.SyncRenewer       = controlAdmin{}
	_ control.AddressResetter   = controlAdmin{}
	_ control.Backuper          = controlAdmin{}
	_ control.StorageMover      = controlAdmin{}
)

// controlAdmin is what the control socket serves (orrby install, uninstall
// and list, #119): the registry's calls, with the states of the page.
type controlAdmin struct {
	reg *addonhost.Registry
	srv *api.Server
	// envBaseURL is ORRBY_BASE_URL ("" when unset), which
	// `orrby admin reset-address` never clears and names when it wins.
	envBaseURL string
}

func (c controlAdmin) List(ctx context.Context) ([]api.AddonRow, error) {
	infos, err := c.reg.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	return c.srv.AddonRows(ctx, infos), nil
}

func (c controlAdmin) Apply(ctx context.Context, actor string, changes []api.AddonChange) ([]api.AddonRow, error) {
	infos, err := c.reg.ApplyChanges(ctx, actor, changes)
	if err != nil {
		return nil, err
	}
	return c.srv.AddonRows(ctx, infos), nil
}

func (c controlAdmin) Impact(ctx context.Context, id string) (api.AddonImpact, error) {
	return c.reg.Impact(ctx, id)
}

// ResetTwoFactor answers `orrby 2fa reset <name>` (control.TwoFactorResetter).
func (c controlAdmin) ResetTwoFactor(ctx context.Context, actor, username string) error {
	return c.srv.ResetTwoFactor(ctx, actor, username)
}

// ResetPassword answers `orrby admin reset-password <name> [--enable]`
// (control.PasswordResetter).
func (c controlAdmin) ResetPassword(ctx context.Context, actor, username string, enable bool) (string, bool, error) {
	return c.srv.ResetPassword(ctx, actor, username, enable)
}

// RenewSyncGeneration answers `orrby sync renew` (control.SyncRenewer).
func (c controlAdmin) RenewSyncGeneration(ctx context.Context, actor string) error {
	return c.srv.RenewSyncGeneration(ctx, actor)
}

// ResetAddress answers `orrby admin reset-address` (control.AddressResetter):
// the saved address is cleared, ORRBY_BASE_URL never.
func (c controlAdmin) ResetAddress(ctx context.Context) (old, env string, err error) {
	old, err = c.srv.ResetBaseURL(ctx)
	return old, c.envBaseURL, err
}

// ResetSecrets answers `orrby secrets reset --yes` (control.SecretsResetter).
func (c controlAdmin) ResetSecrets(ctx context.Context, actor string) (string, error) {
	return c.srv.ResetSecrets(ctx, actor)
}

func (c controlAdmin) ResetSecretsKeeping(ctx context.Context, actor, recovery string) (string, error) {
	return c.srv.ResetSecretsKeeping(ctx, actor, recovery)
}

func (c controlAdmin) FilesKeyID(ctx context.Context) (string, error) {
	return c.srv.FilesKeyID(ctx)
}

func (c controlAdmin) ExportFilesKey(ctx context.Context, actor string) (string, []byte, error) {
	return c.srv.ExportFilesKey(ctx, actor)
}

func (c controlAdmin) ImportFilesKey(ctx context.Context, actor string, key []byte) (string, error) {
	return c.srv.ImportFilesKey(ctx, actor, key)
}

func (c controlAdmin) BackupToFile(ctx context.Context, path, passphrase string, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
	return c.srv.BackupToFile(ctx, path, passphrase, progress)
}

func (c controlAdmin) BackupToFileOpen(ctx context.Context, path string, progress func(serverbackup.Progress)) (serverbackup.Manifest, serverbackup.End, error) {
	return c.srv.BackupToFileOpen(ctx, path, progress)
}

// StorageStatus answers `orrby storage status` (control.StorageMover).
func (c controlAdmin) StorageStatus(ctx context.Context) (api.StorageMoveStatus, error) {
	return c.srv.StorageStatus(ctx)
}

// StorageCancel answers `orrby storage cancel` (control.StorageMover).
func (c controlAdmin) StorageCancel(ctx context.Context, actor string) (api.StorageMoveStatus, error) {
	return c.srv.StorageCancel(ctx, actor)
}

func (c controlAdmin) Configurable(id string) (known, configurable bool) {
	return c.reg.Configurable(id)
}

// logControlFailure says why the control socket did not start. A data folder
// whose path is too long for a Unix socket gets its own line with the path
// length, the limit and what to do (owner's decision, 2026-12-03: the socket
// is opened as before, the failure is made clear).
func logControlFailure(logger *slog.Logger, dataDir string, err error) {
	if errors.Is(err, control.ErrPathTooLong) {
		path := control.SocketPath(dataDir)
		n, limit, _ := control.PathTooLong(path)
		logger.Error("control socket not started: the data folder path is too long for a Unix socket, so the orrby command cannot reach this Orrby. "+
			"Use a shorter ORRBY_DATA_DIR, or a short symbolic link to the data folder (ln -s <data folder> /srv/orrby, then ORRBY_DATA_DIR=/srv/orrby)",
			"path", path, "bytes", n, "limit", limit)
		return
	}
	logger.Error("control socket not started: orrby install, uninstall and list cannot reach this Orrby",
		"error", err.Error())
}
