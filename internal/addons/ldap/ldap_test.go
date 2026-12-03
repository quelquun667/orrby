package ldap

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/addon/addontest"
)

const (
	base      = "dc=orrby,dc=test"
	svcDN     = "cn=svc,ou=service," + base
	svcPass   = "svc-pass"
	alexPass  = "alex-pass"
	staffDN   = "cn=staff,ou=groups," + base
	teamDN    = "cn=team,ou=groups," + base
	adminsDN  = "cn=admins,ou=groups," + base
	peopleDN  = "ou=people," + base
	robinPass = "robin-pass"
)

// fakeDirectory is the core's side of Host.Directory: it records what the
// addon hands it.
type fakeDirectory struct {
	mu     sync.Mutex
	snaps  []addon.Snapshot
	policy []addon.PasswordPolicy
	events []addon.DirectoryEvent
}

func (d *fakeDirectory) RecordAdminAction(_ context.Context, e addon.DirectoryEvent) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, e)
	return nil
}

func (d *fakeDirectory) recorded() []addon.DirectoryEvent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]addon.DirectoryEvent{}, d.events...)
}

func (d *fakeDirectory) ApplySync(_ context.Context, s addon.Snapshot) (addon.SyncReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.snaps = append(d.snaps, s)
	return addon.SyncReport{Created: len(s.Users)}, nil
}

func (d *fakeDirectory) ReportPasswordPolicy(_ context.Context, p addon.PasswordPolicy) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.policy = append(d.policy, p)
	return nil
}

func (d *fakeDirectory) ResolveSIDs(context.Context, []string) (map[string]addon.Principal, error) {
	return nil, nil
}

func guid(n byte) string {
	b := make([]byte, 16)
	b[0], b[15] = n, n
	return string(b)
}

func sid(rid uint32) string {
	b := []byte{1, 5, 0, 0, 0, 0, 0, 5, 21, 0, 0, 0, 1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(b[24:], rid)
	return string(b)
}

// fill gives the fake an AD-like (kind "ad") or OpenLDAP-like directory:
// alex (enabled, admin), sam (disabled), robin (in team, nested in staff),
// out (in no group); staff and team are nested in each other (a loop).
func fill(f *fakeLDAP, kind string) {
	f.add("", map[string][]string{"objectClass": {"top"}, "defaultNamingContext": {base}})
	f.add(base, map[string][]string{"objectClass": {"domainDNS"}, "minPwdLength": {"12"}, "pwdProperties": {"1"}, "lockoutThreshold": {"5"}})
	f.add(svcDN, map[string][]string{"objectClass": {"user"}})
	f.setPassword(svcDN, svcPass)
	person := func(cn string, n byte, uac string) {
		dn := "cn=" + cn + "," + peopleDN
		if kind == KindAD {
			f.add(dn, map[string][]string{"objectClass": {"user"}, "objectCategory": {"person"},
				"sAMAccountName": {cn}, "displayName": {strings.ToUpper(cn)}, "mail": {cn + "@orrby.test"},
				"objectGUID": {guid(n)}, "objectSid": {sid(1000 + uint32(n))}, "userAccountControl": {uac}})
		} else {
			attrs := map[string][]string{"objectClass": {"inetOrgPerson"}, "uid": {cn},
				"displayName": {strings.ToUpper(cn)}, "mail": {cn + "@orrby.test"},
				"entryUUID": {"0000000" + string('0'+n) + "-aaaa-bbbb-cccc-dddddddddddd"}}
			if uac == "514" {
				attrs["nsAccountLock"] = []string{"true"}
			}
			f.add(dn, attrs)
		}
	}
	person("alex", 1, "512")
	person("sam", 2, "514")
	person("robin", 3, "66048")
	person("out", 4, "512")
	f.setPassword("cn=alex,"+peopleDN, alexPass)
	f.setPassword("cn=robin,"+peopleDN, robinPass)
	f.setPassword("cn=sam,"+peopleDN, "sam-pass")
	grp := func(dn string, n byte, members ...string) {
		class := "groupOfNames"
		if kind == KindAD {
			class = "group"
		}
		attrs := map[string][]string{"objectClass": {class}, "cn": {firstRDN(dn)}, "member": members}
		if kind == KindAD {
			attrs["objectGUID"] = []string{guid(100 + n)}
			attrs["objectSid"] = []string{sid(2000 + uint32(n))}
		} else {
			attrs["entryUUID"] = []string{"1000000" + string('0'+n) + "-aaaa-bbbb-cccc-dddddddddddd"}
		}
		f.add(dn, attrs)
	}
	grp(staffDN, 1, "cn=alex,"+peopleDN, "cn=sam,"+peopleDN, teamDN)
	grp(teamDN, 2, "cn=robin,"+peopleDN, staffDN)
	grp(adminsDN, 3, "cn=alex,"+peopleDN)
}

func settingsFor(f *fakeLDAP, kind string) Settings {
	raw, _ := json.Marshal(map[string]any{
		"kind": kind, "servers": []string{f.url()}, "caCert": f.caPEM, "bindDn": svcDN,
		"userBase": peopleDN, "groups": []string{staffDN}, "adminGroup": adminsDN,
	})
	s, err := ParseSettings(raw)
	if err != nil {
		panic(err)
	}
	if kind == KindLDAP {
		s.DisabledAttr = "nsAccountLock"
	}
	return s
}

// started returns an addon started on a fake host, with s applied and the
// service password stored.
func started(t *testing.T, s Settings) (*Addon, *addontest.Host, *fakeDirectory) {
	t.Helper()
	dir := &fakeDirectory{}
	h := &addontest.Host{AddonID: ID, Dir: dir,
		Accounts: map[addon.UserID]addon.Account{1: {ID: 1, Username: "admin", IsAdmin: true}, 2: {ID: 2, Username: "pat"}}}
	a := New()
	ctx := context.Background()
	if err := a.Start(ctx, h); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Stop(ctx) })
	raw, _ := json.Marshal(s)
	if err := a.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if err := setPassword(ctx, h, a.settings, svcPass); err != nil {
		t.Fatal(err)
	}
	return a, h, dir
}

func verify(a *Addon, name, pw string) (addon.VerifyResult, error) {
	return a.VerifyPassword(context.Background(), addon.VerifyRequest{Username: name, Password: addon.NewSecret(pw)})
}

func TestVerifyPassword(t *testing.T) {
	for _, kind := range []string{KindAD, KindLDAP} {
		for _, ldaps := range []bool{true, false} {
			f := startFake(t, ldaps)
			fill(f, kind)
			a, _, _ := started(t, settingsFor(f, kind))

			res, err := verify(a, "alex", alexPass)
			if err != nil || res.Status != addon.VerifyOK || res.User == nil || !res.Member || !res.Active ||
				!res.AdminGroupSet || !res.User.Admin || res.User.ExternalID == "" ||
				res.User.Username != "alex" || res.User.Disabled {
				t.Fatalf("%s ldaps=%v: alex = %+v, %v", kind, ldaps, res, err)
			}
			// robin is a member through team, nested in staff.
			res, err = verify(a, "robin", robinPass)
			if err != nil || res.Status != addon.VerifyOK || !res.Member || res.User.Admin {
				t.Fatalf("%s: robin = %+v, %v", kind, res, err)
			}
			// out is in no group: "ok" means active and member (decision 3
			// of #311), so a right password outside the groups is refused.
			f.setPassword("cn=out,"+peopleDN, "out-pass")
			if res, _ := verify(a, "out", "out-pass"); res.Status != addon.VerifyWrong || res.User != nil {
				t.Fatalf("%s: out = %+v", kind, res)
			}
			// sam is disabled in the directory.
			if res, err := verify(a, "sam", "sam-pass"); err != nil || res.Status == addon.VerifyOK || res.Active {
				t.Fatalf("%s: disabled sam = %+v, %v", kind, res, err)
			}
			// Every bind was over TLS.
			_, binds, _ := f.stats()
			for _, b := range binds {
				if !b.tls {
					t.Fatalf("%s: bind of %q in plain text", kind, b.dn)
				}
			}
		}
	}
}

// Without an admin group the addon never says who is an admin, and says
// that no admin group is set (decision 4 of #311); the snapshot too.
func TestVerifyNoAdminGroup(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	s := settingsFor(f, KindAD)
	s.AdminGroup = ""
	a, _, dir := started(t, s)
	res, err := verify(a, "alex", alexPass)
	if err != nil || res.Status != addon.VerifyOK || res.AdminGroupSet || res.User.Admin {
		t.Fatalf("alex without an admin group = %+v, %v", res, err)
	}
	if _, err := a.Sync(context.Background()); err != nil || len(dir.snaps) != 1 || dir.snaps[0].AdminGroupSet {
		t.Fatalf("sync without an admin group: %v, %+v", err, dir.snaps)
	}
	for _, u := range dir.snaps[0].Users {
		if u.Admin {
			t.Fatalf("%s is an admin without an admin group", u.Username)
		}
	}
	if res := verified(addon.DirectoryUser{ExternalID: "x"}, true, false); res.User.Admin || res.AdminGroupSet {
		t.Fatalf("verified without an admin group = %+v", res)
	}
	for _, u := range []addon.DirectoryUser{{ExternalID: "x", Disabled: true}, {}} {
		if res := verified(u, false, true); res.Status != addon.VerifyWrong || res.Active {
			t.Fatalf("verified(%+v) = %+v", u, res)
		}
	}
}

// A wrong password and an unknown name give exactly the same answer, and
// neither is "unavailable" (the password was submitted, or no account).
func TestVerifyWrongAndUnknownAlike(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	wrong, err1 := verify(a, "alex", "nope")
	unknown, err2 := verify(a, "nobody", "nope")
	if err1 != nil || err2 != nil || !reflect.DeepEqual(wrong, unknown) || wrong.Status != addon.VerifyWrong {
		t.Fatalf("wrong = %+v, %v; unknown = %+v, %v", wrong, err1, unknown, err2)
	}
}

// After a refused bind the answer is a refusal, never "unavailable"
// (contract, decision 6 of #311): a locked account too.
func TestVerifyRefusedBindIsNeverUnavailable(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	f.mu.Lock()
	f.locked[dnKey("cn=alex,"+peopleDN)] = true
	f.mu.Unlock()
	res, err := verify(a, "alex", alexPass)
	if err != nil || res.Status != addon.VerifyLocked {
		t.Fatalf("locked = %+v, %v", res, err)
	}
}

// Once the person's bind was sent, a failure of the bind other than a
// refused password, or of the reading of the groups after it, is a
// refusal too, never "unavailable" (decision 6 of #311): each of these
// attempts counts in the directory's lockout, so it counts in Orrby's.
func TestVerifyFailureAfterBindIsNeverUnavailable(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	f.mu.Lock()
	f.busyBind = dnKey("cn=alex," + peopleDN)
	f.mu.Unlock()
	if res, err := verify(a, "alex", alexPass); err != nil || res.Status != addon.VerifyWrong {
		t.Fatalf("busy bind = %+v, %v", res, err)
	}
	f.mu.Lock()
	f.busyBind, f.failFilter = "", "memberOf"
	f.mu.Unlock()
	if res, err := verify(a, "alex", alexPass); err != nil || res.Status != addon.VerifyWrong {
		t.Fatalf("groups unreadable after the bind = %+v, %v", res, err)
	}
	// Before the bind (the search of the name), it is "unavailable", and
	// the person's bind is not sent.
	f.mu.Lock()
	f.failFilter = "alex"
	f.mu.Unlock()
	_, before, _ := f.stats()
	res, err := verify(a, "alex", alexPass)
	if res.Status != addon.VerifyUnavailable || !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Fatalf("search refused before the bind = %+v, %v", res, err)
	}
	if _, after, _ := f.stats(); len(after) > len(before) && after[len(after)-1].dn == "cn=alex,"+peopleDN {
		t.Fatal("the person's bind was sent although the search failed")
	}
}

func TestVerifyEmptyPasswordNoCall(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	before, _, _ := f.stats()
	res, err := verify(a, "alex", "")
	after, _, _ := f.stats()
	if err != nil || res.Status != addon.VerifyWrong || after != before {
		t.Fatalf("empty password = %+v, %v; connections %d -> %d", res, err, before, after)
	}
	for _, name := range []string{"al\x00ex", "alex\n", strings.Repeat("a", 257), "\xff"} {
		if res, _ := verify(a, name, alexPass); res.Status != addon.VerifyWrong {
			t.Fatalf("name %q = %+v", name, res)
		}
	}
	if after2, _, _ := f.stats(); after2 != before {
		t.Fatalf("a refused name reached the directory: %d -> %d", before, after2)
	}
}

// A name made to change the filter finds no one: "*" would otherwise find
// the only person the filter lets through and sign in as them.
func TestVerifyFilterInjection(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	s := settingsFor(f, KindAD)
	s.UserFilter = "(sAMAccountName=alex)"
	a, _, _ := started(t, s)
	for _, name := range []string{"*", "*)(sAMAccountName=*", "a*", "alex)(|(objectClass=*"} {
		if res, err := verify(a, name, alexPass); err != nil || res.Status != addon.VerifyWrong {
			t.Fatalf("name %q = %+v, %v", name, res, err)
		}
	}
	_, _, filters := f.stats()
	for _, fs := range filters {
		if strings.Contains(fs, "(sAMAccountName=*)") || strings.Contains(fs, "a*") {
			t.Fatalf("unescaped filter sent: %s", fs)
		}
	}
	if !slices.ContainsFunc(filters, func(s string) bool { return strings.Contains(s, `\2a\29\28sAMAccountName=\2a`) }) {
		t.Fatalf("the escaped name is not in the filters: %q", filters)
	}
}

// Without the CA, TLS fails: no bind is sent, the sign-in is unavailable,
// and Test shows the presented certificate.
func TestTLSRefusedWithoutCA(t *testing.T) {
	for _, ldaps := range []bool{true, false} {
		f := startFake(t, ldaps)
		fill(f, KindAD)
		s := settingsFor(f, KindAD)
		s.CACert = ""
		a, _, dir := started(t, s)
		res, err := verify(a, "alex", alexPass)
		if res.Status != addon.VerifyUnavailable || !errors.Is(err, addon.ErrDirectoryUnavailable) {
			t.Fatalf("ldaps=%v: %+v, %v", ldaps, res, err)
		}
		if _, binds, _ := f.stats(); len(binds) != 0 {
			t.Fatalf("ldaps=%v: binds sent without TLS trust: %+v", ldaps, binds)
		}
		rep, err := a.test(context.Background(), s, "")
		// With StartTLS, go-ldap loses the certificate (it formats the
		// handshake's error with %v): only ldaps:// shows it.
		if err != nil || rep.OK || rep.Step != "tls" || rep.Key != keyTLS ||
			(ldaps && (rep.Certificate == nil || !strings.Contains(rep.Certificate.Issuer, "Orrby Test CA"))) {
			t.Fatalf("ldaps=%v: test = %+v, %v", ldaps, rep, err)
		}
		if _, err := a.Sync(context.Background()); err == nil || len(dir.snaps) != 0 {
			t.Fatalf("ldaps=%v: sync without TLS: %v, %d snapshots", ldaps, err, len(dir.snaps))
		}
	}
}

// A server that refuses StartTLS gets no bind at all.
func TestStartTLSRefused(t *testing.T) {
	f := startFake(t, false)
	f.refuseStartTLS = true
	fill(f, KindAD)
	a, _, _ := started(t, settingsFor(f, KindAD))
	res, err := verify(a, "alex", alexPass)
	if res.Status != addon.VerifyUnavailable || !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Fatalf("%+v, %v", res, err)
	}
	if _, binds, _ := f.stats(); len(binds) != 0 {
		t.Fatalf("binds in plain text: %+v", binds)
	}
}

func TestDirectoryDown(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, _, dir := started(t, settingsFor(f, KindAD))
	f.close()
	res, err := verify(a, "alex", alexPass)
	if res.Status != addon.VerifyUnavailable || !errors.Is(err, addon.ErrDirectoryUnavailable) {
		t.Fatalf("%+v, %v", res, err)
	}
	if _, err := a.Sync(context.Background()); err == nil || len(dir.snaps) != 0 {
		t.Fatalf("a sync of a directory down handed %d snapshots (%v)", len(dir.snaps), err)
	}
	st, _ := a.statusNow(context.Background())
	if st.Failures != 1 || st.LastError != keyUnreachable {
		t.Fatalf("status = %+v", st)
	}
}

func TestSync(t *testing.T) {
	for _, kind := range []string{KindAD, KindLDAP} {
		f := startFake(t, true)
		fill(f, kind)
		a, _, dir := started(t, settingsFor(f, kind))
		if _, err := a.Sync(context.Background()); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if len(dir.snaps) != 1 {
			t.Fatalf("%s: %d snapshots", kind, len(dir.snaps))
		}
		snap := dir.snaps[0]
		if !snap.AdminGroupSet {
			t.Fatalf("%s: snapshot without AdminGroupSet although an admin group is set", kind)
		}
		byName := map[string]addon.DirectoryUser{}
		for _, u := range snap.Users {
			byName[u.Username] = u
		}
		names := make([]string, 0, len(byName))
		for n := range byName {
			names = append(names, n)
		}
		sort.Strings(names)
		// staff -> team -> staff is a loop: read once; out is in no group.
		if !reflect.DeepEqual(names, []string{"alex", "robin", "sam"}) {
			t.Fatalf("%s: users %v", kind, names)
		}
		if !byName["sam"].Disabled || byName["alex"].Disabled || byName["robin"].Disabled {
			t.Fatalf("%s: disabled flags %+v", kind, byName)
		}
		if !byName["alex"].Admin || byName["robin"].Admin {
			t.Fatalf("%s: admin flags %+v", kind, byName)
		}
		if len(snap.Groups) != 1 || snap.Groups[0].Name != "staff" || len(snap.Groups[0].Members) != 3 {
			t.Fatalf("%s: groups %+v", kind, snap.Groups)
		}
		if kind == KindAD {
			if byName["alex"].SID != "S-1-5-21-1-2-3-1001" || byName["alex"].ExternalID != "00000001-0000-0000-0000-000000000001" {
				t.Fatalf("ad: ids %+v", byName["alex"])
			}
			if !reflect.DeepEqual(dir.policy, []addon.PasswordPolicy{{MinLength: 12, Complex: true}}) {
				t.Fatalf("ad: policy %+v", dir.policy)
			}
		} else if len(dir.policy) != 0 || byName["alex"].SID != "" {
			t.Fatalf("ldap: policy %+v, sid %q", dir.policy, byName["alex"].SID)
		}
	}
}

// A chosen group gone from the directory stops the sync: nobody is
// handed to the core as gone.
func TestSyncGroupMissing(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	s := settingsFor(f, KindAD)
	s.Groups = append(s.Groups, "cn=gone,ou=groups,"+base)
	a, _, dir := started(t, s)
	if _, err := a.Sync(context.Background()); !errors.Is(err, errGroupMissing) || len(dir.snaps) != 0 {
		t.Fatalf("%v, %d snapshots", err, len(dir.snaps))
	}
}

// Changing the servers erases the stored service password; the same
// servers keep it. A Test of other servers does not erase it.
func TestServersChangeErasesPassword(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	s := settingsFor(f, KindAD)
	a, h, _ := started(t, s)
	ctx := context.Background()
	raw, _ := json.Marshal(s)
	if err := a.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Secrets().Get(ctx, secretField); err != nil {
		t.Fatalf("same servers: %v", err)
	}
	other := s
	other.Servers = []string{"ldaps://evil.example:636"}
	if rep, _ := a.test(ctx, other, ""); rep.Key != keyPasswordAgain {
		t.Fatalf("test of other servers: %+v", rep)
	}
	if _, err := h.Secrets().Get(ctx, secretField); err != nil {
		t.Fatalf("a test erased the password: %v", err)
	}
	raw, _ = json.Marshal(other)
	if err := a.Apply(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Secrets().Get(ctx, secretField); !errors.Is(err, addon.ErrNotFound) {
		t.Fatalf("other servers: the password is still there (%v)", err)
	}
	st, _ := a.statusNow(ctx)
	if st.PasswordSet {
		t.Fatal("status says the password is set")
	}
}

func TestRoutes(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, h, _ := started(t, settingsFor(f, KindAD))
	do := func(caller addon.UserID, method, path, body string) *httptest.ResponseRecorder {
		h.CallerID = caller
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body)))
		return w
	}
	if w := do(2, http.MethodGet, "/status", ""); w.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d", w.Code)
	}
	if w := do(1, http.MethodPut, "/password", `{"password":"n3w-secret"}`); w.Code != http.StatusNoContent {
		t.Fatalf("put password: %d %s", w.Code, w.Body)
	}
	w := do(1, http.MethodGet, "/status", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "n3w-secret") || !strings.Contains(w.Body.String(), `"passwordSet":true`) {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	if w := do(1, http.MethodPut, "/password", `{"password":""}`); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("empty password: %d", w.Code)
	}
	_ = setPassword(context.Background(), h, a.settings, svcPass)
	w = do(1, http.MethodPost, "/test", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) || !strings.Contains(w.Body.String(), `"lockoutThreshold":5`) {
		t.Fatalf("test: %d %s", w.Code, w.Body)
	}
	if w := do(1, http.MethodPost, "/sync", ""); w.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", w.Code, w.Body)
	}
	w = do(1, http.MethodGet, "/groups?q=st", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), staffDN) {
		t.Fatalf("groups: %d %s", w.Code, w.Body)
	}
}

func TestParseSettings(t *testing.T) {
	s, err := ParseSettings(nil)
	if err != nil || s.Configured() || s.IntervalMinutes != 60 || s.UsernameAttr != "sAMAccountName" {
		t.Fatalf("defaults: %+v, %v", s, err)
	}
	bad := map[string]string{
		`{"servers":["http://dc1"]}`:                                    keyServerScheme,
		`{"servers":["ldap://user@dc1"]}`:                               keyServerInvalid,
		`{"servers":["ldaps://a","ldaps://b","ldaps://c","ldaps://d"]}`: keyServersCount,
		`{"caCert":"nope"}`:                                             keyCAInvalid,
		`{"userFilter":"uid=*"}`:                                        keyFilterInvalid,
		`{"usernameAttr":"uid)(x"}`:                                     keyAttrInvalid,
		`{"idAttr":"cn"}`:                                               keyIDAttr,
		`{"kind":"nis"}`:                                                keyKind,
		`{"intervalMinutes":5}`:                                         keyIntervalRange,
		`{"servers":["ldaps://dc1"],"userBase":"` + peopleDN + `"}`:     keyRequired,
		`{"insecureSkipVerify":true}`:                                   keyUnknown,
		`{"bindDn":"not a dn"}`:                                         keyDNInvalid,
	}
	for raw, key := range bad {
		err := (&Addon{}).Validate(context.Background(), json.RawMessage(raw))
		var fe *addon.FieldError
		if !errors.As(err, &fe) || !slices.ContainsFunc(unjoin(err), func(e error) bool {
			return errors.As(e, &fe) && fe.Key == key
		}) {
			t.Errorf("%s: %v, want %s", raw, err, key)
		}
	}
	ok := `{"servers":["LDAPS://DC1.orrby.test"],"bindDn":"` + svcDN + `","userBase":"` + peopleDN + `","groups":["` + staffDN + `"]}`
	s, err = ParseSettings(json.RawMessage(ok))
	if err != nil || s.Servers[0] != "ldaps://dc1.orrby.test:636" {
		t.Fatalf("ok: %+v, %v", s, err)
	}
}

func TestSIDString(t *testing.T) {
	if got := SIDString([]byte(sid(500))); got != "S-1-5-21-1-2-3-500" {
		t.Fatalf("binary: %q", got)
	}
	if got := SIDString([]byte("S-1-5-32-544")); got != "S-1-5-32-544" {
		t.Fatalf("text: %q", got)
	}
	for _, b := range [][]byte{nil, {1, 5}, {2, 0, 0, 0, 0, 0, 0, 5}, []byte("S-1-x")} {
		if got := SIDString(b); got != "" {
			t.Fatalf("%v: %q", b, got)
		}
	}
}

func TestExpiredAndBindStatus(t *testing.T) {
	if expired("0", time.Now()) || expired("9223372036854775807", time.Now()) || !expired("1", time.Now()) || !expired("x", time.Now()) {
		t.Fatal("accountExpires")
	}
}

// The card states what the directory component costs while idle: the
// figure measured on the real binary (about 3 MiB), never "about 0 B".
func TestManifestStatesItsMeasuredIdleMemory(t *testing.T) {
	m := New().Manifest()
	if m.Idle.MemoryBytes != 3<<20 || m.Idle.Tasks != 1 {
		t.Errorf("idle cost %+v, want 3 MiB and one task", m.Idle)
	}
}

// The status keeps the latest syncs, not only the last (found on the screen
// "Latest syncs", which showed one line after eight syncs): at most
// maxHistory, the newest first, a failed one with its message key.
func TestStatusKeepsTheLatestSyncs(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, h, _ := started(t, settingsFor(f, KindAD))
	ctx := context.Background()
	if st, _ := a.statusNow(ctx); st.History == nil || len(st.History) != 0 {
		t.Fatalf("before any sync: %#v, want an empty list (never null)", st.History)
	}
	clock := time.Date(2026, 11, 26, 8, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		clock = clock.Add(time.Minute)
		h.SetClock(clock)
		if _, err := a.Sync(ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.close()
	clock = clock.Add(time.Minute)
	h.SetClock(clock)
	if _, err := a.Sync(ctx); err == nil {
		t.Fatal("a sync of a directory down worked")
	}
	st, _ := a.statusNow(ctx)
	if len(st.History) != maxHistory {
		t.Fatalf("history of %d runs, want %d", len(st.History), maxHistory)
	}
	if st.History[0].Error != keyUnreachable || st.History[0].Report != nil {
		t.Errorf("newest run: %+v, want the failure", st.History[0])
	}
	for i := 1; i < len(st.History); i++ {
		if st.History[i].Error != "" || st.History[i].Report == nil {
			t.Errorf("run %d: %+v, want a report", i, st.History[i])
		}
		if !st.History[i].At.Before(st.History[i-1].At) {
			t.Errorf("run %d is not older than run %d", i, i-1)
		}
	}
	// What the status hands out is a copy.
	st.History[0].Error = "changed"
	if again, _ := a.statusNow(ctx); again.History[0].Error != keyUnreachable {
		t.Error("the status hands out its own list")
	}
}

func (d *fakeDirectory) ApplyRights(context.Context, addon.UserID, addon.RightsImport) (addon.RightsReport, error) {
	return addon.RightsReport{}, nil
}

// The sync an administrator applies anyway joins the history, newest first,
// and the last report; the last sync's date and error stay those of the last
// read of the directory. The list stays at maxHistory.
func TestRecordAppliedSyncJoinsTheHistory(t *testing.T) {
	f := startFake(t, true)
	fill(f, KindAD)
	a, h, _ := started(t, settingsFor(f, KindAD))
	ctx := context.Background()
	clock := time.Date(2026, 11, 27, 8, 0, 0, 0, time.UTC)
	h.SetClock(clock)
	if _, err := a.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	before, _ := a.statusNow(ctx)
	at := clock.Add(time.Hour)
	a.RecordAppliedSync(at, addon.SyncReport{Disabled: 3, Created: 1})
	st, _ := a.statusNow(ctx)
	if len(st.History) != 2 || !st.History[0].At.Equal(at) || st.History[0].Error != "" ||
		st.History[0].Report == nil || st.History[0].Report.Held || st.History[0].Report.Disabled != 3 {
		t.Fatalf("history: %+v", st.History)
	}
	if st.History[1].At != before.History[0].At {
		t.Errorf("the read sync moved: %+v", st.History[1])
	}
	if st.Report == nil || st.Report.Disabled != 3 {
		t.Errorf("last report: %+v", st.Report)
	}
	if !st.LastSync.Equal(*before.LastSync) || st.LastError != before.LastError || st.Failures != before.Failures {
		t.Errorf("the applied sync changed the last read: %+v", st)
	}
	for i := 0; i < 2*maxHistory; i++ {
		a.RecordAppliedSync(at.Add(time.Duration(i)*time.Minute), addon.SyncReport{})
	}
	if st, _ = a.statusNow(ctx); len(st.History) != maxHistory {
		t.Errorf("history of %d runs, want %d", len(st.History), maxHistory)
	}
}
