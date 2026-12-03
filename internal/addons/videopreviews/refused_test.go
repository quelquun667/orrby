package videopreviews

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

// statFails is a Host whose Nodes cannot be read.
type statFails struct{ *addontest.Host }

func (s statFails) Nodes() addon.Nodes { return statFailsNodes{s.Host.Nodes()} }

type statFailsNodes struct{ addon.Nodes }

func (statFailsNodes) Stat(context.Context, string) (addon.Node, error) {
	return addon.Node{}, errors.New("the database is down")
}

// A refused job whose file cannot be read now (not "gone": an error) is not
// dropped: the error is returned and the job stays for the next tick.
func TestARefusedJobIsKeptWhenTheFileCannotBeRead(t *testing.T) {
	e := newEnv(t, true)
	if _, err := e.h.DB().ExecContext(t.Context(), `INSERT INTO a_videopreviews_jobs (node_id, version, not_before) VALUES ('clip', 'v', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := refused(t.Context(), statFails{e.h}, job{nodeID: "clip"}, "refused"); err == nil {
		t.Error("refused() hid the error of a file that could not be read")
	}
	if e.jobs() != 1 {
		t.Errorf("%d jobs after a refusal that could not be settled, want 1", e.jobs())
	}
}

// A video whose source stays refused (a bucket that is down) is tried again
// after a delay that doubles, up to 6 hours, and is given up after 7 days
// with its reason; a change of its content tries it again.
func TestARefusedSourceBacksOffThenIsGivenUp(t *testing.T) {
	e := newEnv(t, true)
	clip := e.video("clip", 640, 360, 10)
	e.change(clip, addon.ChangeCreated)
	e.tools.probeErr["clip"] = fmt.Errorf("node clip: the source does not answer: %w", addon.ErrNotFound)
	e.tick()
	start := e.h.Clock

	want := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute,
		80 * time.Minute, 160 * time.Minute, 320 * time.Minute, 6 * time.Hour, 6 * time.Hour}
	for i, delay := range want {
		e.later(delay - time.Second)
		probes := e.tools.probes
		e.tick()
		if e.tools.probes != probes {
			t.Fatalf("refusal %d: tried again before %s", i+1, delay)
		}
		e.later(time.Second)
		e.tick()
		if e.tools.probes != probes+1 {
			t.Fatalf("refusal %d: not tried again after %s", i+1, delay)
		}
	}

	for range 100 {
		if e.media("clip").State == stateFailed {
			break
		}
		e.later(6 * time.Hour)
		e.tick()
	}
	if e.media("clip").State != stateFailed {
		t.Fatalf("still %q after %s", e.media("clip").State, e.h.Clock.Sub(start))
	}
	if gone := e.h.Clock.Sub(start); gone < 7*24*time.Hour || gone > 7*24*time.Hour+7*time.Hour {
		t.Errorf("given up after %s, want about 7 days", gone)
	}
	var reason string
	if err := e.h.DB().QueryRowContext(t.Context(), `SELECT last_error FROM a_videopreviews_jobs WHERE node_id = 'clip'`).Scan(&reason); err != nil ||
		!strings.Contains(reason, "given up") || !strings.Contains(reason, "the source does not answer") {
		t.Errorf("reason = %q (%v)", reason, err)
	}

	probes := e.tools.probes
	e.later(30 * 24 * time.Hour)
	e.tick()
	if e.tools.probes != probes {
		t.Error("a video given up was tried again with no change")
	}

	// Its content changes while its source is still refused: the count and
	// the clock of the refusals start again, so the next try is 5 minutes
	// away, not 6 hours.
	n := e.h.Files["clip"]
	n.Size++
	e.change(n, addon.ChangeContent)
	e.tick()
	if got := e.count(`SELECT refusals FROM a_videopreviews_jobs WHERE node_id = 'clip'`); got != 1 || e.media("clip").State != statePending {
		t.Errorf("a video given up whose content changed: %d refusals, media %+v, want 1 and pending", got, e.media("clip"))
	}
	delete(e.tools.probeErr, "clip")
	e.later(refusedDelay)
	e.tick()
	if e.media("clip").State != stateReady {
		t.Errorf("a video given up whose content changed: %+v", e.media("clip"))
	}
}
