package calendar

import (
	"net/http"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestDeviceRuleReplacedByNone: a device's rule replaced by "does not
// repeat" (rule null with replaceRule) goes, from the columns and from the
// text: no RRULE is kept in silence.
func TestDeviceRuleReplacedByNone(t *testing.T) {
	e := newEnv(t)
	if _, err := e.put("f.ics", corpusFile(t, "foreign-bysetpos.ics"), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.textAt("f.ics"), "BYSETPOS") {
		t.Fatal("the corpus file has no BYSETPOS rule")
	}
	var got eventJSON
	e.must(alex, http.MethodPatch, "/events/"+e.idOf("f.ics"), `{"rule":null,"replaceRule":true}`, http.StatusOK, &got)
	if got.RuleForeign != nil || got.Rule != nil || got.Repeat != "none" {
		t.Errorf("replaced by none: rule %+v foreign %v repeat %s", got.Rule, got.RuleForeign, got.Repeat)
	}
	if text := e.textAt("f.ics"); strings.Contains(text, "BYSETPOS") {
		t.Errorf("the device's rule is still in the text:\n%s", text)
	}
}
