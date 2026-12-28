package api

import (
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/serverzone"
)

// Changes of the zone while other goroutines log (run with -race): each line
// is whole, its time is a valid one, and the last change is the one in effect,
// stored and logged last.
func TestAdminSettingsServerZoneChangesWhileLogging(t *testing.T) {
	e, admin, logs := zoneEnvWithLogs(t)
	serverzone.Set(time.UTC)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					e.srv.logger.Info("busy line", "goroutine", g, "n", i)
				}
			}
		}()
	}
	names := []string{"Asia/Kolkata", "Europe/Paris", "machine", "America/Sao_Paulo"}
	for i := range 24 {
		rec := e.do(http.MethodPatch, "/api/v1/admin/settings", map[string]any{"timeZone": names[i%len(names)]}, withCookie(admin))
		wantStatus(t, rec, http.StatusOK)
	}
	close(stop)
	wg.Wait()
	last := names[23%len(names)]
	if v, _ := storedZone(t, e.db); v != last {
		t.Errorf("key %q, want %q", v, last)
	}
	if z := serverzone.Current().String(); z != last {
		t.Errorf("zone in effect %q, want %q", z, last)
	}
	busy := logLines(t, logs.copied(), "busy line")
	if len(busy) == 0 {
		t.Fatal("no line logged while the zone changed")
	}
	for _, l := range busy {
		if ts, _ := l["time"].(string); ts == "" {
			t.Fatalf("a line without its time: %v", l)
		} else if _, err := time.Parse(time.RFC3339Nano, ts); err != nil {
			t.Fatalf("time %q: %v", ts, err)
		}
	}
	changes := logLines(t, logs.copied(), zoneChangedMsg)
	if len(changes) != 24 {
		t.Errorf("%d change lines, want 24", len(changes))
	}
	if a := e.zoneAudits(); len(a) != 24 {
		t.Errorf("%d audit entries, want 24", len(a))
	}
}
