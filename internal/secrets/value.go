package secrets

import (
	"fmt"
	"log/slog"
)

// redacted is what a Value shows everywhere but Reveal.
const redacted = "[redacted]"

// Value holds a secret in clear. It cannot leak by accident: fmt (every
// verb), slog, encoding/json and encoding.TextMarshaler users all get
// "[redacted]". Only Reveal returns the secret.
//
// The secret sits behind a pointer: fmt cannot call the methods of a Value
// held in an unexported struct field, and then prints the field itself, which
// shows only an address.
type Value struct {
	p *string
}

// NewValue wraps a secret.
func NewValue(s string) Value { return Value{p: &s} }

// Reveal returns the secret in clear. Call it only where the secret is used
// (an S3 client, an OIDC exchange), never to log or answer a request.
func (v Value) Reveal() string {
	if v.p == nil {
		return ""
	}
	return *v.p
}

// IsZero reports whether the secret is empty.
func (v Value) IsZero() bool { return v.p == nil || *v.p == "" }

// String implements fmt.Stringer.
func (v Value) String() string { return redacted }

// GoString implements fmt.GoStringer (%#v).
func (v Value) GoString() string { return redacted }

// Format implements fmt.Formatter, so that no verb (%d, %x...) falls back to
// printing the struct's fields.
func (v Value) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(redacted)) }

// LogValue implements slog.LogValuer.
func (v Value) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON implements json.Marshaler.
func (v Value) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// MarshalText implements encoding.TextMarshaler.
func (v Value) MarshalText() ([]byte, error) { return []byte(redacted), nil }
