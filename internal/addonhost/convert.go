package addonhost

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/tools"
)

// convertCore is what Host.Converter needs of the API server
// (*api.Server): a conversion through the Tools service, and a file added
// next to another one as a person.
type convertCore interface {
	ToolsAvailable(ctx context.Context) bool
	ConvertMedia(ctx context.Context, nodeID string, o tools.ConvertOptions, w io.Writer) error
	AddDerivedFile(ctx context.Context, d api.DerivedFile, produce func(w io.Writer) error) (store.Node, error)
	QuotaLeft(ctx context.Context, userID int64, nodeID string) (int64, bool, error)
	DiscardDerived(key string) error
}

func (h *host) Converter() addon.Converter { return hostConverter{h} }

// hostConverter runs the conversions of an addon through the API server.
type hostConverter struct{ h *host }

func (c hostConverter) core() (convertCore, error) {
	if err := c.h.live(); err != nil {
		return nil, err
	}
	cc, ok := c.h.r.core.(convertCore)
	if !ok {
		return nil, addon.ErrToolsUnavailable
	}
	return cc, nil
}

// key keeps the keys of two addons apart.
func (c hostConverter) key(k string) string { return "addon:" + c.h.id + ":" + k }

func (c hostConverter) Available(ctx context.Context) bool {
	cc, err := c.core()
	return err == nil && cc.ToolsAvailable(ctx)
}

func (c hostConverter) Room(ctx context.Context, owner addon.UserID, nodeID string) (int64, bool, error) {
	cc, err := c.core()
	if err != nil {
		return 0, false, err
	}
	left, limited, err := cc.QuotaLeft(ctx, int64(owner), nodeID)
	switch {
	case errors.Is(err, api.ErrNoFile):
		return 0, false, fmt.Errorf("node %s: %w", nodeID, addon.ErrNotFound)
	case errors.Is(err, api.ErrDerivedForbidden):
		return 0, false, fmt.Errorf("node %s: %w", nodeID, addon.ErrForbidden)
	}
	return left, limited, err
}

func (c hostConverter) Convert(ctx context.Context, cv addon.Conversion) (addon.Node, error) {
	cc, err := c.core()
	if err != nil {
		return addon.Node{}, err
	}
	if cv.Key == "" {
		return addon.Node{}, errors.New("addon host: a conversion needs a key")
	}
	n, err := cc.AddDerivedFile(ctx, api.DerivedFile{
		UserID: int64(cv.Owner), NextTo: cv.NodeID, Name: cv.Name, Key: c.key(cv.Key),
		MaxSize: cv.MaxSize, Estimate: cv.Estimate,
	}, func(w io.Writer) error {
		return cc.ConvertMedia(ctx, cv.NodeID, tools.ConvertOptions{
			Action: cv.Action, MaxSide: cv.MaxSide, MaxBytes: cv.MaxSize, Progress: cv.Progress,
		}, w)
	})
	if err != nil {
		return addon.Node{}, convertError(cv.NodeID, err)
	}
	return nodeOf(n), nil
}

func (c hostConverter) Discard(_ context.Context, key string) error {
	cc, err := c.core()
	if err != nil {
		return err
	}
	return cc.DiscardDerived(c.key(key))
}

// convertError sorts an error of a conversion for the addon (the contract
// of addon.Converter); a Tools error it does not know goes through
// toolsError, as the probes'.
func convertError(nodeID string, err error) error {
	var te *tools.Error
	switch {
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, api.ErrDerivedQuota):
		return fmt.Errorf("%w: %w", addon.ErrQuotaExceeded, err)
	case errors.Is(err, api.ErrDerivedTooLarge):
		return fmt.Errorf("%w: %w", addon.ErrTooLarge, err)
	case errors.Is(err, api.ErrDerivedForbidden):
		return fmt.Errorf("%w: %w", addon.ErrForbidden, err)
	case errors.Is(err, api.ErrNoRoom):
		return fmt.Errorf("%w: %w", addon.ErrDiskFull, err)
	case errors.As(err, &te):
		switch te.Code {
		case "too_large":
			return fmt.Errorf("%w: %w", addon.ErrTooLarge, err)
		case "too_long":
			return fmt.Errorf("%w: %w", addon.ErrTooLong, err)
		case "unsupported":
			return fmt.Errorf("%w: %w", addon.ErrUnsupported, err)
		case "timeout":
			return fmt.Errorf("%w: %w", addon.ErrTimedOut, err)
		}
	}
	return toolsError(nodeID, err)
}
