package reminders

import (
	"net/http"
	"strings"
	"testing"
)

// A rule only a device understands needs its date as much as one of ours: the
// web keeps the "date" box off until the rule is replaced, and the server
// refuses a `due: null` that would leave the rule without a date (REV160 web).
func TestDeviceRuleKeepsItsDate(t *testing.T) {
	e := newEnv(t)
	tasks := string(readCorpus(t, "tasksorg-recurring-todo.ics"))
	foreign := strings.Replace(tasks, "RRULE:FREQ=WEEKLY;BYDAY=SA", "RRULE:FREQ=MONTHLY;BYDAY=MO,TU,WE,TH,FR;BYSETPOS=-1", 1)
	e.mustPut(alex, "f.ics", []byte(foreign))
	j := e.jsonOf(alex, "f.ics")
	if j.RuleForeign == nil || j.Due == nil {
		t.Fatalf("foreign %+v", j)
	}
	rec := e.do(alex, http.MethodPatch, "/reminders/"+j.ID, `{"due":null}`)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"repeat":"needs_date"`) {
		t.Fatalf("the date of a device's rule removed = %d %s", rec.Code, rec.Body)
	}
	if after := e.jsonOf(alex, "f.ics"); after.Due == nil || after.RuleForeign == nil {
		t.Errorf("a refused change still moved something: %+v", after)
	}
	// The date can change, as long as it stays.
	e.must(alex, http.MethodPatch, "/reminders/"+j.ID, `{"due":{"date":"2026-03-21","time":"09:00","tz":"`+j.Due.TZ+`"}}`, http.StatusOK, &j)
	if j.Due == nil || j.RuleForeign == nil {
		t.Errorf("a new date: %+v", j)
	}
}
