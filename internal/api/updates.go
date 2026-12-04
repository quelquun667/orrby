package api

// The check for a new version (internal/update): what Administration >
// About shows of it (GET /admin/about, field updates), what GET /auth/me
// tells administrators (field update), and the switch (PATCH
// /admin/settings, field updateCheck). Only administrators see any of it
// (owner's decision, 2026-12-04).

import (
	"context"
	"net/http"
	"runtime"
	"time"

	"github.com/quelquun667/orrby/internal/update"
)

// UpdateChecker is the checker running in the background (*update.Checker).
type UpdateChecker interface {
	// Wake tells it the switch changed.
	Wake()
	// Recheck tells it the switch was turned back on: it asks at once.
	Recheck()
	// Checking reports that the request Recheck asked for is not done.
	Checking() bool
}

// adminUpdatesJSON is AdminUpdates in web/src/lib/api/types.ts.
type adminUpdatesJSON struct {
	Enabled bool `json:"enabled"`
	// Checking: turned back on, its request not done yet.
	Checking bool `json:"checking"`
	// State is update.Status: off, pending, available, up_to_date or
	// unreleased_build.
	State string `json:"state"`
	// Current is the running build; Latest the latest release kept ("").
	Current string `json:"current"`
	Latest  string `json:"latest"`
	// ReleaseURL is the page of Latest, built by Orrby ("").
	ReleaseURL string `json:"releaseUrl"`
	// CheckedAt is the last request that succeeded, AttemptAt the last one.
	CheckedAt *string `json:"checkedAt"`
	AttemptAt *string `json:"attemptAt"`
	// Error is the code of the last request when it failed (""), and
	// ErrorStatus its HTTP status.
	Error       string `json:"error"`
	ErrorStatus int    `json:"errorStatus"`
	// Install is docker (the published image) or binary; Arch the
	// processor, for the archive's name.
	Install string `json:"install"`
	Arch    string `json:"arch"`
}

// meUpdateJSON is GET /auth/me's update (MeUpdate): an administrator's
// notice that a newer release is out.
type meUpdateJSON struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
}

func timeOrNil(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	v := t.UTC().Format(time.RFC3339)
	return &v
}

// adminUpdates is GET /admin/about's updates.
func (s *Server) adminUpdates(ctx context.Context) (adminUpdatesJSON, error) {
	on, st, err := update.Read(ctx, s.q)
	if err != nil {
		return adminUpdatesJSON{}, err
	}
	out := adminUpdatesJSON{
		Enabled: on,
		State:   update.Status(on, s.version, st.Latest),
		Current: update.Display(s.version),
		Install: s.install,
		Arch:    runtime.GOARCH,
	}
	if !on {
		return out, nil
	}
	out.Checking = s.updates != nil && s.updates.Checking()
	out.Latest = st.Latest
	out.ReleaseURL = update.ReleaseURL(st.Latest)
	out.CheckedAt, out.AttemptAt = timeOrNil(st.CheckedAt), timeOrNil(st.AttemptAt)
	out.Error, out.ErrorStatus = st.Error, st.Status
	return out, nil
}

// meUpdate is GET /auth/me's update: nil unless admin and a newer release
// is out, decided now against the running build.
func (s *Server) meUpdate(ctx context.Context, admin bool) (*meUpdateJSON, error) {
	if !admin {
		return nil, nil
	}
	on, st, err := update.Read(ctx, s.q)
	if err != nil || !update.Available(on, s.version, st.Latest) {
		return nil, err
	}
	return &meUpdateJSON{Current: update.Display(s.version), Latest: st.Latest}, nil
}

// updateCheckOn reads the switch (on when never written).
func (s *Server) updateCheckOn(ctx context.Context) (bool, error) {
	v, err := s.setting(ctx, update.SettingEnabled, "true")
	return v != "false", err
}

// saveUpdateCheck saves the switch and tells the checker: turned back on,
// it asks at once.
func (s *Server) saveUpdateCheck(r *http.Request, on bool) error {
	was, err := s.updateCheckOn(r.Context())
	if err != nil {
		return err
	}
	v := "false"
	if on {
		v = "true"
	}
	if err := s.setSettingAudited(r, update.SettingEnabled, v); err != nil { // #277
		return err
	}
	switch {
	case s.updates == nil:
	case on && !was:
		s.updates.Recheck()
	case on != was:
		s.updates.Wake()
	}
	return nil
}
