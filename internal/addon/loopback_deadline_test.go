package addon

import (
	"io"
	"net/http"
	"testing"
	"time"
)

// tus sets deadlines through http.ResponseController at each read of a
// body; an in-process round trip answers them without an error, so the
// log gets no warning for each read.
func TestHandlerTransportDeadlines(t *testing.T) {
	var errs []error
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		rc := http.NewResponseController(w)
		errs = append(errs, rc.SetReadDeadline(time.Now()), rc.SetWriteDeadline(time.Now()), rc.EnableFullDuplex())
	})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPatch, "http://orrby/api/v1/upload/x", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := HandlerTransport(h).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if len(errs) != 3 {
		t.Fatalf("got %d results, want 3", len(errs))
	}
	for i, err := range errs {
		if err != nil {
			t.Errorf("call %d = %v, want nil", i, err)
		}
	}
}
