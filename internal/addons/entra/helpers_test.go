package entra

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
	"github.com/quelquun667/orrby/internal/addons/entra/fakegraph"
)

const (
	tenant    = "11111111-1111-4111-8111-111111111111"
	clientID  = "22222222-2222-4222-8222-222222222222"
	secret    = "S3cret-value-7f3a~marker" //nolint:gosec // G101: a test value
	gStaff    = "33333333-0000-4000-8000-000000000001"
	gTeam     = "33333333-0000-4000-8000-000000000002"
	gAdmins   = "33333333-0000-4000-8000-000000000003"
	gPublic   = "33333333-0000-4000-8000-000000000004"
	gHidden   = "33333333-0000-4000-8000-000000000005"
	gMissing  = "33333333-0000-4000-8000-0000000000ff"
	pAlex     = "44444444-0000-4000-8000-000000000001"
	pSam      = "44444444-0000-4000-8000-000000000002"
	pRobin    = "44444444-0000-4000-8000-000000000003"
	pGina     = "44444444-0000-4000-8000-000000000004"
	pOutside  = "44444444-0000-4000-8000-000000000005"
	ssoIssuer = "https://login.microsoftonline.com/" + tenant + "/v2.0"
)

func ptr[T any](v T) *T { return &v }

// tenantData is a small tenant: staff holds alex, sam and the nested team
// (robin, gina the guest); admins (a closed security group) holds alex and
// outside, who is in no synced group; public is a Microsoft 365 public
// group; hidden hides its members.
func tenantData() fakegraph.Options {
	return fakegraph.Options{Tenant: tenant, ClientID: clientID, Secret: secret,
		People: []fakegraph.Person{
			{ID: pAlex, UPN: "Alex.Martin@contoso.com", DisplayName: "Alex Martin", Mail: "alex@contoso.com", UserType: "Member", Enabled: ptr(true)},
			{ID: pSam, UPN: "sam@contoso.com", DisplayName: "Sam", UserType: "Member", Enabled: ptr(false)},
			{ID: pRobin, UPN: "robin@contoso.com", DisplayName: "Robin", UserType: "Member"},
			{ID: pGina, UPN: "gina_example.com#EXT#@contoso.com", DisplayName: "Gina", Mail: "gina@example.com", UserType: "Guest", Enabled: ptr(true)},
			{ID: pOutside, UPN: "boss@contoso.com", DisplayName: "Boss", UserType: "Member", Enabled: ptr(true)},
		},
		Groups: []fakegraph.Group{
			{ID: gStaff, DisplayName: "Staff", Security: ptr(true), Members: []string{pAlex, pSam, gTeam}},
			{ID: gTeam, DisplayName: "Team", Security: ptr(true), Members: []string{pRobin, pGina}},
			{ID: gAdmins, DisplayName: "OrrbyAdmins", Security: ptr(true), Visibility: "Private", Members: []string{pAlex, pOutside}},
			{ID: gPublic, DisplayName: "Everyone", GroupTypes: []string{"Unified"}, Visibility: "Public", Security: ptr(false), Members: []string{pAlex}},
			{ID: gHidden, DisplayName: "Secret club", GroupTypes: []string{"Unified"}, Visibility: "HiddenMembership", Members: []string{pAlex}},
		}}
}

// fakeDir is the core's side of Host.Directory.
type fakeDir struct {
	mu     sync.Mutex
	snaps  []addon.Snapshot
	events []addon.DirectoryEvent
	sso    addon.SSOStatus
	apply  func(addon.Snapshot) (addon.SyncReport, error)
}

func (d *fakeDir) ApplySync(_ context.Context, s addon.Snapshot) (addon.SyncReport, error) {
	d.mu.Lock()
	d.snaps = append(d.snaps, s)
	apply := d.apply
	d.mu.Unlock()
	if apply != nil {
		return apply(s)
	}
	return addon.SyncReport{Created: len(s.Users)}, nil
}

func (d *fakeDir) ReportPasswordPolicy(context.Context, addon.PasswordPolicy) error { return nil }
func (d *fakeDir) ResolveSIDs(context.Context, []string) (map[string]addon.Principal, error) {
	return nil, nil
}
func (d *fakeDir) ApplyRights(context.Context, addon.UserID, addon.RightsImport) (addon.RightsReport, error) {
	return addon.RightsReport{}, nil
}
func (d *fakeDir) RecordAdminAction(_ context.Context, e addon.DirectoryEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, e)
	return nil
}
func (d *fakeDir) SSOStatus(context.Context) (addon.SSOStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sso, nil
}

func (d *fakeDir) applied() []addon.Snapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]addon.Snapshot{}, d.snaps...)
}

func (d *fakeDir) recorded() []addon.DirectoryEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]addon.DirectoryEvent{}, d.events...)
}

// lockedBuffer is the server's log, written from several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// env is a started addon on a fake tenant.
type env struct {
	a   *Addon
	h   *addontest.Host
	f   *fakegraph.Server
	dir *fakeDir
	log *lockedBuffer

	mu    sync.Mutex
	waits []time.Duration
}

func (e *env) waited() []time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]time.Duration{}, e.waits...)
}

// baseSettings syncs staff, with admins as the administrators group.
func baseSettings() Settings {
	return Settings{Cloud: "global", TenantID: tenant, ClientID: clientID, Groups: []string{gStaff},
		AdminGroup: gAdmins, IntervalMinutes: 60}
}

// setup starts the addon on the fake f (a new one from opts when f is
// nil), with s saved and the secret stored. The waits between two tries
// are recorded, not slept.
func setup(t *testing.T, opts fakegraph.Options, s Settings) *env {
	t.Helper()
	e := &env{f: fakegraph.New(t, opts), log: &lockedBuffer{},
		dir: &fakeDir{sso: addon.SSOStatus{Added: true, Issuer: ssoIssuer, Profile: true}}}
	e.h = &addontest.Host{AddonID: ID, Dir: e.dir, Log: e.log, CallerID: 1,
		Accounts: map[addon.UserID]addon.Account{1: {ID: 1, Username: "admin", IsAdmin: true}, 2: {ID: 2, Username: "pat"}}}
	e.a = New()
	e.a.resolve = func(string) (Endpoints, *x509.CertPool, bool) {
		return endpoints(e.f.URL(), e.f.URL(), "https://login.microsoftonline.com"), e.f.CertPool(), true
	}
	e.a.wait = func(ctx context.Context, d time.Duration) error {
		e.mu.Lock()
		e.waits = append(e.waits, d)
		e.mu.Unlock()
		return ctx.Err()
	}
	ctx := context.Background()
	if err := e.a.Start(ctx, e.h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.a.Stop(ctx) })
	e.apply(t, s)
	if err := putSecret(ctx, e.h, e.a.settings, secret); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) apply(t *testing.T, s Settings) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.a.Apply(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
}

// call sends one request to the addon's routes, as the admin.
func (e *env) call(t *testing.T, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var b []byte
	if body != nil {
		var err error
		if b, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(b))
	rec := httptest.NewRecorder()
	e.a.Handler().ServeHTTP(rec, req)
	return rec
}

// mustNotHold fails when any of texts holds one of secrets.
func mustNotHold(t *testing.T, where string, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			t.Errorf("%s holds %q:\n%s", where, s, text)
		}
	}
}

// problemKey is the key of a route's error answer.
func problemKey(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("not an error answer (%d): %s", rec.Code, rec.Body.String())
	}
	return body.Error.Code
}

func eventsText(evs []addon.DirectoryEvent) string { return fmt.Sprintf("%+v", evs) }

var _ = http.MethodGet
