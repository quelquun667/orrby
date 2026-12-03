package addon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type ctxKey struct{}

// The in-process transport streams, keeps the status and headers, and
// never hands the caller's context values to the handler.
func TestHandlerTransport(t *testing.T) {
	var sawValue any
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawValue = r.Context().Value(ctxKey{})
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Got", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(strings.ToUpper(string(body))))
	})
	ctx := context.WithValue(t.Context(), ctxKey{}, "session")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://x/api/v1/a", strings.NewReader("abc"))
	req.Header.Set("Authorization", "Bearer t")
	resp, err := HandlerTransport(h).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || string(got) != "ABC" || resp.Header.Get("X-Got") != "Bearer t" {
		t.Fatalf("resp = %d %q %v", resp.StatusCode, got, resp.Header)
	}
	if sawValue != nil {
		t.Errorf("the handler saw the caller's context value %v", sawValue)
	}

	// Nothing written: an empty 200.
	resp, err = HandlerTransport(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).RoundTrip(req.Clone(t.Context()))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("empty: %v %v", resp, err)
	}
	_ = resp.Body.Close()

	// No API: ErrNoAPI.
	resp, err = HandlerTransport(nil).RoundTrip(req.Clone(t.Context()))
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrNoAPI) {
		t.Errorf("nil handler: %v", err)
	}
}

// A body the caller stops reading ends the handler's context.
func TestHandlerTransportCloseCancels(t *testing.T) {
	done := make(chan error, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		for {
			if _, err := w.Write(make([]byte, 1024)); err != nil {
				done <- r.Context().Err()
				return
			}
		}
	})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://x/", nil)
	resp, err := HandlerTransport(h).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadFull(resp.Body, make([]byte, 4096))
	_ = resp.Body.Close()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("handler context after close: %v", err)
	}
}
