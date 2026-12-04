package reminders

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// An import whose spool the host refuses answers before reading the body:
// 507 reminders_disk_full when the disk of the data lacks its margin, 500
// for a host that gives this addon no spool (addontest answers
// addon.ErrNoLoopback); nothing is written either way.
func TestImportSpoolRefused(t *testing.T) {
	e := newEnv(t)
	body := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nBEGIN:VTODO\r\nUID:a\r\nSUMMARY:x\r\nEND:VTODO\r\nEND:VCALENDAR\r\n"
	e.h.Spooler = func() (*os.File, error) { return nil, fmt.Errorf("spool: %w", addon.ErrDiskFull) }
	if code := e.errorCode(alex, http.MethodPost, "/import/merge", body, http.StatusInsufficientStorage); code != "reminders_disk_full" {
		t.Errorf("no room for the spool: %q, want reminders_disk_full", code)
	}
	e.h.Spooler = nil
	if code := e.errorCode(alex, http.MethodPost, "/import/merge", body, http.StatusInternalServerError); code != "internal" {
		t.Errorf("no spool for this addon: %q, want internal", code)
	}
	if got := e.exportICS(alex); len(got) == 0 || strings.Contains(got, "BEGIN:VTODO") {
		t.Errorf("a reminder was imported without a spool:\n%s", got)
	}
}

