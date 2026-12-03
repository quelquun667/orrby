package api

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// An addon's handler sets the read deadline of its connection through
// http.ResponseController (the Devices addon bounds each wait for the
// bytes of a send's PUT that way): every wrapper of the ResponseWriter
// between the server and the addon (request log, chi, StripPrefix) lets
// it through, in HTTP/1.1 and in HTTP/2, and the deadline does cut a body
// that stops coming.
func TestAddonReadDeadlineThroughTheRouter(t *testing.T) {
	for _, h2 := range []bool{false, true} {
		name := "HTTP/1.1"
		if h2 {
			name = "HTTP/2"
		}
		t.Run(name, func(t *testing.T) {
			type outcome struct {
				proto   string
				setErr  error
				readErr error
			}
			got := make(chan outcome, 1)
			addon := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rc := http.NewResponseController(w)
				err := rc.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
				_, rerr := io.ReadAll(r.Body)
				got <- outcome{r.Proto, err, rerr}
				w.WriteHeader(http.StatusRequestTimeout)
			})
			reg := fakeAddons{
				states:   map[string]AddonState{"devices": AddonRunning},
				handlers: map[string]http.Handler{"devices": addon},
			}
			e := newEnv(t, func(o *Options) { o.Addons = reg })
			admin := e.setupAdmin()
			ts := httptest.NewUnstartedServer(e.h)
			ts.EnableHTTP2 = h2
			if h2 {
				ts.StartTLS()
			} else {
				ts.Start()
			}
			defer ts.Close()

			pr, pw := io.Pipe()
			defer func() { _ = pw.Close() }()
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, ts.URL+"/api/v1/addons/devices/sends/x/content", pr)
			if err != nil {
				t.Fatal(err)
			}
			req.ContentLength = 1000
			req.Header.Set("Origin", ts.URL)
			if h2 {
				// Over TLS the session cookie is __Host- (#329); one of the old
				// name opened after the upgrade is refused.
				admin = &http.Cookie{Name: hostPrefix + admin.Name, Value: admin.Value} //nolint:gosec // a request cookie
			}
			req.AddCookie(admin)
			go func() {
				if res, err := ts.Client().Do(req); err == nil {
					_ = res.Body.Close()
				}
			}()
			_, _ = pw.Write([]byte("abc"))
			select {
			case o := <-got:
				if wantProto := map[bool]string{false: "HTTP/1.1", true: "HTTP/2.0"}[h2]; o.proto != wantProto {
					t.Fatalf("served in %s, want %s", o.proto, wantProto)
				}
				if o.setErr != nil {
					t.Errorf("SetReadDeadline through the router: %v", o.setErr)
				}
				if !errors.Is(o.readErr, os.ErrDeadlineExceeded) {
					t.Errorf("read of a stalled body = %v, want the deadline exceeded", o.readErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the deadline did not cut the stalled body")
			}
		})
	}
}
