package addonhost

import (
	"context"
	"errors"

	"github.com/quelquun667/orrby/internal/api"
)

// AccessCore is the part of the core that says who may use a component
// (*api.Server, #78): the rule is read at each call, never kept here.
type AccessCore interface {
	AddonAllowed(ctx context.Context, userID int64, id string) (bool, error)
}

var _ AccessCore = (*api.Server)(nil)

// errNoAccessCore: the core given to Boot cannot say who may use a
// component. The guard then refuses rather than lets in.
var errNoAccessCore = errors.New("addon host: no core for the access rule")

// addonAllowed reports whether the account userID may use the addon id: yes
// at once for an addon marked ForServer, which has no rule; otherwise the
// core's AccessCore. Without one (a core that does not implement it) it
// fails: an error is never "allowed".
func (r *Registry) addonAllowed(ctx context.Context, userID int64, id string) (bool, error) {
	if r.ForServer(id) {
		return true, nil
	}
	c, ok := r.core.(AccessCore)
	if !ok {
		return false, errNoAccessCore
	}
	return c.AddonAllowed(ctx, userID, id)
}
