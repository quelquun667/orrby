package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/tools"
)

func listedAddon(id string, needsTools bool, state string) adminAddonJSON {
	a := adminAddonJSON{ID: id, NeedsTools: needsTools}
	if state != "" {
		a.State = &state
	}
	return a
}

// The decision to tell the administrator that the Tools container is no
// longer needed (owner's decision, 2026-12-03): a pure function of whether
// the service is a container, whether it answers, and the components listed.
func TestToolsUnneeded(t *testing.T) {
	cases := []struct {
		name      string
		container bool
		answers   bool
		addons    []adminAddonJSON
		want      bool
	}{
		{"no component at all", true, true, nil, true},
		{"only components that do not need Tools", true, true,
			[]adminAddonJSON{listedAddon("notes", false, "added"), listedAddon("history", false, "error")}, true},
		{"video previews and convert never added", true, true,
			[]adminAddonJSON{listedAddon("videopreviews", true, ""), listedAddon("convert", true, "")}, true},
		{"both removed, data kept", true, true,
			[]adminAddonJSON{listedAddon("videopreviews", true, "removed"), listedAddon("convert", true, "removed")}, true},
		{"one added and running", true, true,
			[]adminAddonJSON{listedAddon("videopreviews", true, "added"), listedAddon("convert", true, "removed")}, false},
		{"one added, in error", true, true,
			[]adminAddonJSON{listedAddon("videopreviews", true, "error"), listedAddon("convert", true, "")}, false},
		{"one added, waiting for Tools", true, true,
			[]adminAddonJSON{listedAddon("videopreviews", true, "waiting_tools")}, false},
		{"the container does not answer", true, false, []adminAddonJSON{listedAddon("videopreviews", true, "removed")}, false},
		{"no container: ffmpeg runs inside Orrby", false, true, []adminAddonJSON{listedAddon("videopreviews", true, "removed")}, false},
	}
	for _, tc := range cases {
		if got := toolsUnneeded(tc.container, tc.answers, tc.addons); got != tc.want {
			t.Errorf("%s: toolsUnneeded = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// remoteTools is a Tools service that answers its health check and reads the
// sample video, as the container does.
func remoteTools(t *testing.T) *tools.Client {
	t.Helper()
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"format":"mov","duration":1,"streams":[]}`))
	}))
	t.Cleanup(service.Close)
	c, err := tools.NewClient(tools.ClientConfig{ServiceURL: service.URL, BlobBase: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Available(t.Context()) {
		t.Fatal("the fake Tools service does not answer")
	}
	return c
}

// catalogAddons is an AddonAdmin with a catalog chosen by the test.
type catalogAddons struct {
	fakeAddons
	infos []AddonInfo
}

func (c catalogAddons) Catalog(context.Context) ([]AddonInfo, error) {
	return append([]AddonInfo(nil), c.infos...), nil
}

func (catalogAddons) Impact(context.Context, string) (AddonImpact, error) { return AddonImpact{}, nil }

func (catalogAddons) ApplyChanges(context.Context, string, []AddonChange) ([]AddonInfo, error) {
	return nil, nil
}

// GET /admin/addons says toolsUnneeded when the container answers and the
// components that need it are removed or never added, and not otherwise;
// without a client it never says it (the local ffmpeg, which has no
// container, is covered by TestClientRemote in internal/tools).
func TestAdminAddonsSaysWhenToolsIsUnneeded(t *testing.T) {
	info := func(id string, needsTools bool, stored string, live AddonState) AddonInfo {
		return AddonInfo{ID: id, NameKey: "n", DescriptionKey: "d", Version: "1", NeedsTools: needsTools,
			Stored: stored, Live: live, AddedAt: time.Unix(1_700_000_000, 0)}
	}
	remote := remoteTools(t)
	cases := []struct {
		name   string
		client *tools.Client
		infos  []AddonInfo
		want   bool
	}{
		{"both removed, the container answers", remote,
			[]AddonInfo{info("videopreviews", true, "removed", AddonAbsent), info("convert", true, "removed", AddonAbsent)}, true},
		{"never added, the container answers", remote, []AddonInfo{info("videopreviews", true, "", AddonAbsent)}, true},
		{"video previews still added", remote,
			[]AddonInfo{info("videopreviews", true, "added", AddonRunning), info("convert", true, "removed", AddonAbsent)}, false},
		{"video previews added, in error", remote,
			[]AddonInfo{info("videopreviews", true, "added", AddonInError)}, false},
		{"no Tools client, both removed", nil,
			[]AddonInfo{info("videopreviews", true, "removed", AddonAbsent)}, false},
	}
	for _, tc := range cases {
		e := newEnv(t, func(o *Options) { o.Addons = catalogAddons{infos: tc.infos}; o.Tools = tc.client })
		rec := e.do(http.MethodGet, "/api/v1/admin/addons", nil, withCookie(e.setupAdmin()))
		wantStatus(t, rec, http.StatusOK)
		var got struct {
			ToolsAvailable bool `json:"toolsAvailable"`
			ToolsUnneeded  bool `json:"toolsUnneeded"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.ToolsUnneeded != tc.want {
			t.Errorf("%s: toolsUnneeded = %v, want %v (toolsAvailable %v)", tc.name, got.ToolsUnneeded, tc.want, got.ToolsAvailable)
		}
	}
}

// The notice comes from the last answer of the Tools service, and once no
// component uses the service nothing else asks it again: when a check runs,
// the page reads again, so a stopped container takes the notice away.
func TestToolsAwaitedWhileTheNoticeShows(t *testing.T) {
	removed := []adminAddonJSON{listedAddon("videopreviews", true, "removed")}
	cases := []struct {
		name               string
		checking, unneeded bool
		addons             []adminAddonJSON
		want               bool
	}{
		{"a check runs while the notice shows", true, true, removed, true},
		{"no check runs", false, true, removed, false},
		{"a check runs, no notice, nothing waits", true, false, removed, false},
		{"a check runs, a component waits for Tools", true, false,
			[]adminAddonJSON{listedAddon("videopreviews", true, "waiting_tools")}, true},
	}
	for _, tc := range cases {
		if got := toolsAwaited(tc.addons, tc.checking, tc.unneeded); got != tc.want {
			t.Errorf("%s: toolsAwaited = %v, want %v", tc.name, got, tc.want)
		}
	}
}
