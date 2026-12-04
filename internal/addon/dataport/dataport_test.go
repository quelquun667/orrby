package dataport

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestRunning: one import at a time for a person, others free; the end
// frees the person.
func TestRunning(t *testing.T) {
	var g Running
	end, ok := g.Begin(1)
	if !ok {
		t.Fatal("the first import refused")
	}
	if _, ok := g.Begin(1); ok {
		t.Error("a second import of the same person runs")
	}
	endOther, ok := g.Begin(addon.UserID(2))
	if !ok {
		t.Error("another person waits")
	}
	end()
	end2, ok := g.Begin(1)
	if !ok {
		t.Fatal("the person is not freed by the end")
	}
	end2()
	endOther()
}

// TestResultShape: empty lists are [] not null; past MaxListed entries
// count in more; names are cut at 100 characters.
func TestResultShape(t *testing.T) {
	r := NewResult()
	b, _ := json.Marshal(r)
	if string(b) != `{"added":0,"updated":0,"unchanged":0,"skipped":[],"simplified":[],"more":0}` {
		t.Errorf("empty result = %s", b)
	}
	r.Simplify("nothing lost", nil)
	for i := range MaxListed + 3 {
		if i%2 == 0 {
			r.Skip(strings.Repeat("é", 150), TooLarge)
		} else {
			r.Simplify("x", []string{LostAlarm})
		}
	}
	if len(r.Skipped)+len(r.Simplified) != MaxListed || r.More != 3 {
		t.Errorf("listed %d, more %d", len(r.Skipped)+len(r.Simplified), r.More)
	}
	if n := len([]rune(r.Skipped[0].Name)); n != 100 {
		t.Errorf("name of %d characters", n)
	}
	if Name("bad\xffbyte") != "bad�byte" {
		t.Errorf("invalid UTF-8 = %q", Name("bad\xffbyte"))
	}
}

// TestWriteError: the error answer of the addons.
func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusConflict, "import_running", "busy")
	if rec.Code != http.StatusConflict || rec.Header().Get("Content-Type") != "application/json" ||
		strings.TrimSpace(rec.Body.String()) != `{"error":{"code":"import_running","message":"busy"}}` {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}
