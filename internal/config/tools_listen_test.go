package config

import "testing"

// An IPv4-mapped unspecified address is every interface too: Go listens on
// "[::]" for "[::ffff:0.0.0.0]:8090".
func TestParseToolsListenMappedUnspecified(t *testing.T) {
	for _, bad := range []string{"[::ffff:0.0.0.0]:8090", "[::ffff:0:0]:8090"} {
		if err := ParseToolsListen(bad); err == nil {
			t.Errorf("ParseToolsListen(%q) accepted", bad)
		}
	}
}
