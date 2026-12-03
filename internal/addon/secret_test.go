package addon_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/quelquun667/orrby/internal/addon"
)

func TestSecretNeverShowsItsValue(t *testing.T) {
	s := addon.NewSecret("hunter2")
	if got, err := json.Marshal(s); err != nil || string(got) != `"[redacted]"` {
		t.Errorf("json.Marshal = %s, %v", got, err)
	}
	if got, err := json.Marshal(map[string]addon.Secret{"k": s}); err != nil || string(got) != `{"k":"[redacted]"}` {
		t.Errorf("json.Marshal in a map = %s, %v", got, err)
	}
	if got, err := s.MarshalText(); err != nil || string(got) != "[redacted]" {
		t.Errorf("MarshalText = %s, %v", got, err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d"} {
		if got := fmt.Sprintf(verb, s); got != "[redacted]" {
			t.Errorf("Sprintf(%s) = %q", verb, got)
		}
	}
	if s.Reveal() != "hunter2" {
		t.Errorf("Reveal = %q", s.Reveal())
	}
}
