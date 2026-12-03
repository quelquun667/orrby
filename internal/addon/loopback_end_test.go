package addon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// closeSignal is a request body that tells when it is closed.
type closeSignal struct {
	io.Reader
	once   sync.Once
	closed chan struct{}
}

func (c *closeSignal) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

// A body nobody reads or closes does not keep the handler blocked once the
// caller's context ends, and the request's body is closed (A-F1, #279).
func TestHandlerTransportEnds(t *testing.T) {
	returned := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		defer close(returned)
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 32<<10)
		for {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	})
	ctx, cancel := context.WithCancel(t.Context())
	body := &closeSignal{Reader: strings.NewReader("x"), closed: make(chan struct{})}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPut, "http://x/a", body)
	resp, err := HandlerTransport(h).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	cancel() // the body was never read
	select {
	case <-returned:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler is still blocked writing a body nobody reads")
	}
	select {
	case <-body.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the request's body was not closed")
	}
}

// A panic in the middle of the body ends it with an error, never with a
// clean end of a truncated body (A-F1, #279).
func TestHandlerTransportPanic(t *testing.T) {
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("half"))
		panic("boom")
	})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://x/a", nil)
	resp, err := HandlerTransport(h).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if !errors.Is(err, errHandlerPanic) {
		t.Errorf("read %q, %v: want errHandlerPanic", got, err)
	}
}

// The loopback capability: only webdav may declare it, and only a manifest
// that declares it gets it (A-H1, #279).
func TestManifestCapabilities(t *testing.T) {
	m := func(id string, caps ...string) Manifest {
		return Manifest{ID: id, NameKey: "addon_x_name", DescriptionKey: "addon_x_description", Version: "0.1.0", Capabilities: caps}
	}
	if err := Validate(m("webdav", CapAPILoopback), nil); err != nil {
		t.Errorf("webdav with the loopback: %v", err)
	}
	for _, bad := range []Manifest{m("notes", CapAPILoopback), m("webdav", "admin"), m("webdav", "API-loopback")} {
		if err := Validate(bad, nil); !errors.Is(err, ErrInvalidManifest) {
			t.Errorf("Validate(%s %v) = %v, want ErrInvalidManifest", bad.ID, bad.Capabilities, err)
		}
	}
	if !LoopbackAllowed("webdav", m("webdav", CapAPILoopback)) {
		t.Error("webdav that declares it is not granted the loopback")
	}
	for _, c := range []struct {
		id string
		m  Manifest
	}{{"webdav", m("webdav")}, {"notes", m("notes", CapAPILoopback)}, {"webdav", m("notes", CapAPILoopback)}, {"notes", m("webdav", CapAPILoopback)}} {
		if LoopbackAllowed(c.id, c.m) {
			t.Errorf("LoopbackAllowed(%s, %s %v)", c.id, c.m.ID, c.m.Capabilities)
		}
	}
}
