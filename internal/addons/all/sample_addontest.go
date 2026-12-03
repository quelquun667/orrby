//go:build addontest

package all

import (
	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest/sample"
)

// The sample addon is registered only in builds with -tags addontest (tests
// and CI), never in a release.
func init() {
	extra = append(extra, func() addon.Addon { return sample.New() })
}
