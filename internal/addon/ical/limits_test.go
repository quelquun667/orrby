package ical

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// event is a VCALENDAR holding one VEVENT of the lines body, then a small
// VEVENT "Next".
func event(body string) string {
	return "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\nSUMMARY:Alex\r\nUID:a\r\n" + body +
		"BEGIN:VALARM\r\nACTION:DISPLAY\r\nEND:VALARM\r\nEND:VEVENT\r\n" +
		"BEGIN:VEVENT\r\nSUMMARY:Next\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n"
}

// params is a line with n parameters of one value each.
func params(n int) string {
	var b strings.Builder
	b.WriteString("X-A")
	for i := range n {
		fmt.Fprintf(&b, ";P%d=v", i)
	}
	b.WriteString(":x\r\n")
	return b.String()
}

// values is a line with one parameter of n values.
func values(n int) string {
	return "X-A;P=" + strings.Repeat("v,", n-1) + "v:x\r\n"
}

// TestDecodeComponentLimits: a component over a limit of the reader comes
// TooLarge, named by its SUMMARY and empty; the next one reads as usual.
func TestDecodeComponentLimits(t *testing.T) {
	big := "X-A:" + strings.Repeat("a", 200<<10) + "\r\n"
	for name, body := range map[string]string{
		"bytes":       strings.Repeat(big, MaxComponent/(200<<10)+1),
		"params":      params(MaxParams + 1),
		"values":      values(MaxParamValues + 1),
		"name":        "X-" + strings.Repeat("A", MaxName) + ":x\r\n",
		"param name":  "X-A;" + strings.Repeat("P", MaxName+1) + "=v:x\r\n",
		"many values": strings.Repeat(values(MaxParamValues), MaxComponent/(paramCost*MaxParamValues)+1),
	} {
		_, comps := decodeAll(t, event(body))
		if len(comps) != 2 {
			t.Fatalf("%s: %d components", name, len(comps))
		}
		c := comps[0]
		if !c.TooLarge || len(c.Props) != 1 || c.Text("SUMMARY") != "Alex" || len(c.Children) != 0 {
			t.Errorf("%s: TooLarge %v, props %d, children %d", name, c.TooLarge, len(c.Props), len(c.Children))
		}
		if comps[1].TooLarge || comps[1].Text("SUMMARY") != "Next" {
			t.Errorf("%s: the next component is %+v", name, comps[1])
		}
	}
	// At the limits, the component reads whole.
	body := params(MaxParams) + values(MaxParamValues) + "X-" + strings.Repeat("A", MaxName-2) + ":x\r\n" +
		strings.Repeat(big, MaxComponent/(200<<10)-1)
	_, comps := decodeAll(t, event(body))
	if c := comps[0]; c.TooLarge || !c.Has("UID") || !c.HasChild("VALARM") {
		t.Errorf("at the limits: TooLarge %v, UID %v, VALARM %v", c.TooLarge, c.Has("UID"), c.HasChild("VALARM"))
	}
	// Over the budget by properties alone, or by children alone.
	for name, body := range map[string]string{
		"properties": strings.Repeat(big, MaxComponent/(200<<10)+1),
		"children":   strings.Repeat("BEGIN:VALARM\r\nEND:VALARM\r\n", MaxComponent/len("BEGIN:VALARM")+1),
	} {
		_, comps := decodeAll(t, "BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\nSUMMARY:Alex\r\n"+body+"END:VTODO\r\nEND:VCALENDAR\r\n")
		if c := comps[0]; !c.TooLarge || len(c.Props) != 1 || len(c.Children) != 0 {
			t.Errorf("%s alone: TooLarge %v, props %d, children %d", name, c.TooLarge, len(c.Props), len(c.Children))
		}
	}
	// A SUMMARY after the limit still names the component.
	_, comps = decodeAll(t, "BEGIN:VCALENDAR\r\nBEGIN:VTODO\r\n"+params(MaxParams+1)+"SUMMARY:Late\r\nEND:VTODO\r\nEND:VCALENDAR\r\n")
	if c := comps[0]; !c.TooLarge || c.Text("SUMMARY") != "Late" {
		t.Errorf("late summary: TooLarge %v, %q", c.TooLarge, c.Text("SUMMARY"))
	}
}

// TestDecodeCalendarLimits: the same limits in the VCALENDAR's own
// properties, several VCALENDARs together, refuse the file.
func TestDecodeCalendarLimits(t *testing.T) {
	big := "X-A:" + strings.Repeat("a", 200<<10) + "\r\n"
	for name, data := range map[string]string{
		"bytes":  strings.Repeat("BEGIN:VCALENDAR\r\n"+big+"END:VCALENDAR\r\n", MaxComponent/(200<<10)+1),
		"params": "BEGIN:VCALENDAR\r\n" + params(MaxParams+1) + "END:VCALENDAR\r\n",
		"values": "BEGIN:VCALENDAR\r\n" + values(MaxParamValues+1) + "END:VCALENDAR\r\n",
	} {
		_, err := Decode(strings.NewReader(data), func(_, _ *Component) error { return nil })
		if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

// TestDecodeDepth: MaxDepth levels open then closed read; one more is
// refused, even closed.
func TestDecodeDepth(t *testing.T) {
	nest := func(levels int) string {
		var b strings.Builder
		b.WriteString("BEGIN:VCALENDAR\r\n")
		for i := 1; i < levels; i++ {
			fmt.Fprintf(&b, "BEGIN:X%d\r\n", i)
		}
		for i := levels - 1; i >= 1; i-- {
			fmt.Fprintf(&b, "END:X%d\r\n", i)
		}
		b.WriteString("END:VCALENDAR\r\n")
		return b.String()
	}
	decodeAll(t, nest(MaxDepth))
	_, err := Decode(strings.NewReader(nest(MaxDepth+1)), func(_, _ *Component) error { return nil })
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("%d levels: err = %v, want ErrInvalid", MaxDepth+1, err)
	}
}

// TestDecodeProps: a component of MaxProps properties reads, one more is
// refused.
func TestDecodeProps(t *testing.T) {
	file := func(n int) string {
		return "BEGIN:VCALENDAR\r\nBEGIN:VEVENT\r\n" + strings.Repeat("X-A:1\r\n", n) + "END:VEVENT\r\nEND:VCALENDAR\r\n"
	}
	_, comps := decodeAll(t, file(MaxProps))
	if len(comps[0].Props) != MaxProps {
		t.Errorf("%d properties read", len(comps[0].Props))
	}
	_, err := Decode(strings.NewReader(file(MaxProps+1)), func(_, _ *Component) error { return nil })
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("%d properties: err = %v, want ErrInvalid", MaxProps+1, err)
	}
}
