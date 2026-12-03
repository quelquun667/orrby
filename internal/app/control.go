package app

import (
	"context"

	"github.com/quelquun667/orrby/internal/addonhost"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/control"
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
)

// controlAdmin is what the control socket serves (orrby install, uninstall
// and list, #119): the registry's calls, with the states of the page.
type controlAdmin struct {
	reg *addonhost.Registry
	srv *api.Server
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

// ResetSecrets answers `orrby secrets reset --yes` (control.SecretsResetter).
func (c controlAdmin) ResetSecrets(ctx context.Context, actor string) (string, error) {
	return c.srv.ResetSecrets(ctx, actor)
}

func (c controlAdmin) Configurable(id string) (known, configurable bool) {
	return c.reg.Configurable(id)
}
