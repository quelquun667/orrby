package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/config"
)

// What the listener bound is checked, not only what ORRBY_TOOLS_LISTEN says:
// an address (or a name) that ends up on every interface is refused, and
// Orrby goes on without the Tools service.
func TestSetupToolsRefusesEveryInterface(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	for _, addr := range []string{"[::ffff:0.0.0.0]:0", "0.0.0.0:0", "[::]:0"} {
		logs.Reset()
		c, ln := setupTools(t.Context(), config.Config{ToolsListen: addr, ToolsURL: config.DefaultToolsURL}, logger)
		if c != nil || ln != nil {
			if ln != nil {
				t.Errorf("%s: the internal listener runs on %s", addr, ln.Addr())
				_ = ln.Close()
			}
			continue
		}
		if !strings.Contains(logs.String(), "every interface") {
			t.Errorf("%s: the refusal was not logged:\n%s", addr, logs.String())
		}
	}
}
