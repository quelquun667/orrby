package tools

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// In the Tools container (no Limits) a program may still write no file and
// no core dump: a crafted file could otherwise fill the container's /tmp
// (security review of 2026-11-18).
func TestNoFileAndNoCoreWithoutLimits(t *testing.T) {
	written := filepath.Join(t.TempDir(), "written")
	// The write runs in a subshell, which SIGXFSZ ends; the script goes on
	// and names the core limit it was given as the format.
	// The program waits (2 s at most) for the limits, which are applied just
	// after it starts and before its proxy forwards a byte: a real program
	// reads the file first, this one does not.
	probe := script(t, "ffprobe", `i=0
while [ "$(ulimit -c)" != 0 ] && [ $i -lt 200 ]; do sleep 0.01; i=$((i+1)); done
(printf 'some bytes' > `+written+`) 2>/dev/null
cat <<EOF
{"format":{"format_name":"core-$(ulimit -c)","duration":"1.0"},"streams":[]}
EOF`)
	// The program inherits this process's core limit: raised, so that only
	// applyLimits can bring it to 0.
	var orig unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_CORE, &orig); err != nil {
		t.Fatal(err)
	}
	if orig.Max == 0 {
		t.Skip("the hard core limit is 0 here: nothing to lower")
	}
	raised := orig
	raised.Cur = min(orig.Max, 1<<20)
	if err := unix.Setrlimit(unix.RLIMIT_CORE, &raised); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Setrlimit(unix.RLIMIT_CORE, &orig) })
	ts := newServer(t, "unused", probe, func(c *Config) { c.Limits = Limits{} })
	resp, b := post(t, ts, "/v1/probe", `{"url":"`+okURL+`"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d body %s", resp.StatusCode, b)
	}
	if !strings.Contains(string(b), `"format":"core-0"`) {
		t.Errorf("the program could write a core dump: %s", b)
	}
	if st, err := os.Stat(written); err == nil && st.Size() != 0 {
		t.Errorf("the program wrote %d bytes to a file", st.Size())
	}
}
