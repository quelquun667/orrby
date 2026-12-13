package calendar

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

// idOf is the id of the event a device named href.
func (e *env) idOf(href string) string {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRowContext(e.t.Context(), `SELECT id FROM a_calendar_events WHERE href = ?`, href).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return strconv.FormatInt(id, 10)
}

// errorOf is the code and field of an error answer.
func errorOf(t *testing.T, rec *httptest.ResponseRecorder, body string) string {
	t.Helper()
	i := strings.Index(body, `"code":"`)
	if i < 0 {
		return body
	}
	code := strings.SplitN(body[i+8:], `"`, 2)[0]
	if j := strings.Index(body, `"field":"`); j >= 0 {
		code += " " + strings.SplitN(body[j+9:], `"`, 2)[0]
	}
	if j := strings.Index(body, `"fields":{`); j >= 0 {
		code += " " + strings.SplitN(body[j+10:], `}`, 2)[0]
	}
	return strconv.Itoa(rec.Code) + " " + code
}

// The rule of the web (RepeatRule), and the refusals of the contract: a
// rule with repeat, a device's rule without replaceRule, a field cut, a
// rule for one occurrence.
func TestWebRuleAndRefusals(t *testing.T) {
	e := newEnv(t)
	start := `"start":{"date":"2026-12-03","time":"09:00"},"end":{"date":"2026-12-03","time":"10:00"},"tz":"Europe/Paris"`
	rule := `{"freq":"weekly","interval":2,"days":["MO","TH"],"monthly":null,"until":null,"count":10}`
	var got eventJSON
	e.must(alex, "POST", "/events", `{"title":"Cours",`+start+`,"rule":`+rule+`}`, http.StatusCreated, &got)
	if got.Rule == nil || got.Rule.Interval != 2 || len(got.Rule.Days) != 2 || got.Rule.Count != 10 || got.Repeat != "weekly" {
		t.Fatalf("rule = %+v, repeat %s", got.Rule, got.Repeat)
	}
	for body, want := range map[string]string{
		`{"title":"x",` + start + `,"rule":` + rule + `,"repeat":"weekly"}`:                                                        `422 validation "rule":"conflict"`,
		`{"title":"x",` + start + `,"rule":{"freq":"weekly","interval":1,"days":["MO"],"monthly":null,"until":null,"count":null}}`: `422 validation "rule":"start_not_occurrence"`,
	} {
		rec := e.do(alex, "POST", "/events", body)
		if got := errorOf(t, rec, rec.Body.String()); got != want {
			t.Errorf("%s = %s, want %s", body, got, want)
		}
	}
	rec := e.do(alex, "PATCH", "/events/"+got.ID+"?occurrence=2026-12-14T09:00", `{"rule":null}`)
	if code := errorOf(t, rec, rec.Body.String()); code != `422 validation "rule":"not_for_one"` {
		t.Errorf("a rule for one occurrence = %s", code)
	}

	// A device's rule: shown by its first date, kept unless replaced.
	if _, err := e.put("f.ics", corpusFile(t, "foreign-bysetpos.ics"), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	id := e.idOf("f.ics")
	e.must(alex, "PATCH", "/events/"+id, `{"repeat":"none","until":""}`, http.StatusOK, &got)
	if got.RuleForeign == nil || got.Rule != nil {
		t.Errorf("an older page's repeat dropped the device's rule: %+v", got)
	}
	daily := `{"freq":"daily","interval":1,"days":[],"monthly":null,"until":null,"count":3}`
	rec = e.do(alex, "PATCH", "/events/"+id, `{"rule":`+daily+`}`)
	if code := errorOf(t, rec, rec.Body.String()); code != "409 calendar_foreign_rule" {
		t.Errorf("a device's rule changed without replaceRule = %s", code)
	}
	e.must(alex, "PATCH", "/events/"+id, `{"rule":`+daily+`,"replaceRule":true}`, http.StatusOK, &got)
	if got.RuleForeign != nil || got.Rule == nil || got.Rule.Count != 3 {
		t.Errorf("replaceRule = %+v %+v", got.Rule, got.RuleForeign)
	}

	// A description cut is read only in the web.
	if _, err := e.put("long.ics", corpusFile(t, "long-description.ics"), addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	rec = e.do(alex, "PATCH", "/events/"+e.idOf("long.ics"), `{"description":"court"}`)
	if code := errorOf(t, rec, rec.Body.String()); code != "409 calendar_truncated description" {
		t.Errorf("a description cut changed = %s", code)
	}

	// One occurrence of a device's series changed, another deleted: a
	// RECURRENCE-ID and an EXDATE in its text.
	body := corpusFile(t, "apple-weekly-alarm.ics")
	if _, err := e.put("a.ics", body, addon.SyncPut{}); err != nil {
		t.Fatal(err)
	}
	d := mustDerive(t, body)
	rs := d.series().rs()
	c1, _ := rs.Next(d.f.start)
	c2, _ := rs.Next(c1)
	a := "/events/" + e.idOf("a.ics")
	e.must(alex, "PATCH", a+"?occurrence="+url.QueryEscape(c1.String()), `{"title":"Exception"}`, http.StatusOK, nil)
	e.must(alex, "DELETE", a+"?occurrence="+url.QueryEscape(c2.String()), "", http.StatusNoContent, nil)
	var text []byte
	_ = e.a.Get(t.Context(), alex, "events", []string{"a.ics"}, true, func(it addon.SyncItem) error { text = it.Data; return nil })
	for _, want := range []string{"RECURRENCE-ID", "SUMMARY:Exception", "EXDATE", "BEGIN:VALARM"} {
		if !bytes.Contains(text, []byte(want)) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	assertConsistent(t, e.db, alex)
}
