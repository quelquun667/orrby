package addontest

import (
	"context"

	"github.com/quelquun667/orrby/internal/addon"
)

// Converter returns Conversions, or a Converter that is never available.
func (h *Host) Converter() addon.Converter {
	if h.Conversions == nil {
		return noConverter{}
	}
	return h.Conversions
}

type noConverter struct{}

func (noConverter) Available(context.Context) bool { return false }

func (noConverter) Room(context.Context, addon.UserID, string) (int64, bool, error) {
	return 0, false, addon.ErrToolsUnavailable
}

func (noConverter) Convert(context.Context, addon.Conversion) (addon.Node, error) {
	return addon.Node{}, addon.ErrToolsUnavailable
}

func (noConverter) Discard(context.Context, string) error { return nil }
