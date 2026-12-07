package reminders

import (
	"net/http"
	"strings"
	"testing"
)

// TestDeviceRuleReplacedByNone: a device's rule replaced by "does not
// repeat" (rule null with replaceRule) goes, from the columns and from the
// text; rule null without replaceRule says what is there and keeps it.
func TestDeviceRuleReplacedByNone(t *testing.T) {
	e := newEnv(t)
	tasks := string(readCorpus(t, "tasksorg-recurring-todo.ics"))
	foreign := strings.Replace(tasks, "RRULE:FREQ=WEEKLY;BYDAY=SA", "RRULE:FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", 1)
	e.mustPut(alex, "f.ics", []byte(foreign))
	j := e.jsonOf(alex, "f.ics")
	if j.RuleForeign == nil {
		t.Fatalf("no device's rule: %+v", j)
	}
	var got reminderJSON
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"rule":null}`, http.StatusOK, &got)
	if got.RuleForeign == nil {
		t.Fatalf("rule null without replaceRule dropped the device's rule: %+v", got)
	}
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"rule":null,"replaceRule":true}`, http.StatusOK, &got)
	if got.RuleForeign != nil || got.Rule != nil || got.Repeat != Once {
		t.Errorf("replaced by none: rule %+v foreign %v repeat %s", got.Rule, got.RuleForeign, got.Repeat)
	}
	if it, _ := e.get(alex, "f.ics"); strings.Contains(string(it.Data), "RRULE") {
		t.Errorf("the device's rule is still in the text:\n%s", it.Data)
	}
}
