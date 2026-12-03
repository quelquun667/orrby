package secrets

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// A Value in an unexported field cannot be reached by fmt's method lookup:
// fmt prints the field itself, which must not show the secret.
func TestValueInUnexportedFieldRedacted(t *testing.T) {
	type config struct {
		bucket string
		secret Value
	}
	c := config{bucket: "photos", secret: NewValue(plain)}
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		noPlain(t, "fmt "+f, fmt.Sprintf(f, c))
		noPlain(t, "fmt "+f+" (pointer)", fmt.Sprintf(f, &c))
	}
	noPlain(t, "fmt.Errorf", fmt.Errorf("connect with %+v: %w", c, errors.New("refused")).Error())

	var logs bytes.Buffer
	slog.New(slog.NewTextHandler(&logs, nil)).Info("x", "config", c, "ptr", &c)
	noPlain(t, "slog text", logs.String())
	logs.Reset()
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("x", "config", c, "ptr", &c)
	noPlain(t, "slog JSON", logs.String())
	if c.secret.Reveal() != plain {
		t.Errorf("Reveal() = %q", c.secret.Reveal())
	}
}

func TestValueString(t *testing.T) {
	if got := NewValue(plain).String(); got != redacted {
		t.Errorf("String() = %q", got)
	}
}

func TestValueGoString(t *testing.T) {
	if got := NewValue(plain).GoString(); got != redacted {
		t.Errorf("GoString() = %q", got)
	}
}

func TestValueFormat(t *testing.T) {
	// Called through fmt, which would otherwise print the fields.
	for _, f := range []string{"%v", "%d", "%x", "%10.3f"} {
		if got := fmt.Sprintf(f, NewValue(plain)); got != redacted {
			t.Errorf("Sprintf(%q) = %q", f, got)
		}
	}
}

func TestValueLogValue(t *testing.T) {
	if got := NewValue(plain).LogValue(); got.Kind() != slog.KindString || got.String() != redacted {
		t.Errorf("LogValue() = %v", got)
	}
}

func TestValueMarshalJSON(t *testing.T) {
	out, err := NewValue(plain).MarshalJSON()
	if err != nil || string(out) != `"`+redacted+`"` || !json.Valid(out) {
		t.Errorf("MarshalJSON() = %s, %v", out, err)
	}
}

func TestValueMarshalText(t *testing.T) {
	out, err := NewValue(plain).MarshalText()
	if err != nil || string(out) != redacted {
		t.Errorf("MarshalText() = %s, %v", out, err)
	}
}

func TestValueZero(t *testing.T) {
	var v Value
	if !v.IsZero() || v.Reveal() != "" || !NewValue("").IsZero() || NewValue("x").IsZero() {
		t.Error("IsZero or Reveal wrong on empty values")
	}
	if !strings.Contains(fmt.Sprint(v), redacted) {
		t.Errorf("zero Value prints %q", fmt.Sprint(v))
	}
}

// The format version is part of the associated data: a value relabelled with
// another version does not open even if that version were accepted.
func TestVersionBoundToValue(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := e.open(t)
	aead, _ := s.unlocked()
	forged, err := sealAs(aead, formatV1+1, "s3.secret", []byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	forged[0] = formatV1
	if _, err := e.db.ExecContext(ctx, "INSERT INTO secrets (name, value) VALUES ('s3.secret', ?)", forged); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Get(ctx, "s3.secret"); !errors.Is(err, ErrCorrupt) {
		t.Errorf("Get(relabelled) = %q, %v; want ErrCorrupt", got.Reveal(), err)
	}
}
