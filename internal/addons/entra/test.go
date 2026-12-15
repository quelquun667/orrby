package entra

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/quelquun667/orrby/internal/addon"
)

// TestReport is what "Test the connection" found (EntraTestReport in
// types.ts): the first step that failed (Step, Key), or OK. Nothing is
// saved.
type TestReport struct {
	OK            bool          `json:"ok"`
	Step          int           `json:"step"`
	Key           string        `json:"key"`
	Group         *GroupRef     `json:"group,omitempty"`
	Permission    string        `json:"permission,omitempty"`
	Issuer        string        `json:"issuer,omitempty"`
	People        int           `json:"people"`
	PeopleAtLeast bool          `json:"peopleAtLeast"`
	// GuestsSkipped is the guests of the synced groups left out, as the
	// sync leaves them (IncludeGuests false): People never counts them.
	GuestsSkipped int `json:"guestsSkipped"`
	Groups        []TestGroup   `json:"groups"`
	Warnings      []TestWarning `json:"warnings"`
}

// GroupRef names a group.
type GroupRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TestGroup is one synced group the test read.
type TestGroup struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	People int    `json:"people"`
}

// TestWarning does not stop the test: a synced group anyone of the tenant
// may join.
type TestWarning struct {
	Key   string   `json:"key"`
	Group GroupRef `json:"group"`
}

// The permissions step 2 checks.
const (
	permUsers  = "User.Read.All"
	permGroups = "GroupMember.Read.All"
)

// postTest tries the sent settings (the saved ones without) with the sent
// secret or, for the same cloud, tenant and application only, the stored
// one. It saves nothing.
func (a *Addon) postTest(w http.ResponseWriter, r *http.Request, h addon.Host) {
	var body struct {
		Settings json.RawMessage `json:"settings"`
		Secret   *string         `json:"secret"`
	}
	if r.ContentLength != 0 && json.NewDecoder(r.Body).Decode(&body) != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	_, s, err := a.running()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "addon_in_error", "the Entra ID addon is stopped")
		return
	}
	if len(body.Settings) > 0 {
		if s, err = ParseSettings(body.Settings); err != nil {
			writeFields(w, err)
			return
		}
	}
	if s.TenantID == "" || s.ClientID == "" {
		fields := []error{}
		if s.TenantID == "" {
			fields = append(fields, &addon.FieldError{Field: "tenantId", Key: keyTenant})
		}
		if s.ClientID == "" {
			fields = append(fields, &addon.FieldError{Field: "clientId", Key: keyClient})
		}
		writeFields(w, errors.Join(fields...))
		return
	}
	secret := ""
	if body.Secret != nil {
		if !validSecret(*body.Secret) {
			writeError(w, http.StatusUnprocessableEntity, "addon_entra_secret_invalid", "enter the client secret")
			return
		}
		secret = *body.Secret
	} else if secret, err = readSecret(r.Context(), h, s, false); err != nil && !errors.Is(err, errNoSecret) {
		writeError(w, http.StatusInternalServerError, "internal", "the secret could not be read")
		return
	}
	if !a.allow(&a.tests, testsPerMinute, h.Now()) {
		writeError(w, http.StatusTooManyRequests, "addon_entra_test_busy", "too many tests, try again in a minute")
		return
	}
	rep := a.test(r.Context(), h, s, secret)
	reason := "ok"
	if !rep.OK {
		reason = rep.Key
	}
	recordAdmin(r.Context(), h, addon.DirectoryEvent{Action: addon.DirectoryEntraTested, Target: s.Cloud, Reason: reason})
	writeJSON(w, http.StatusOK, rep)
}

// test runs the four steps; the first that fails stops it.
func (a *Addon) test(ctx context.Context, h addon.Host, s Settings, secret string) TestReport {
	rep := TestReport{Groups: []TestGroup{}, Warnings: []TestWarning{}}
	stop := func(step int, err error) TestReport {
		rep.Step, rep.Key = step, keyOf(err)
		var p *problemErr
		if errors.As(err, &p) {
			if p.group != "" {
				rep.Group = &GroupRef{ID: p.group, Name: p.groupName}
			}
			rep.Permission = p.permission
		}
		if rep.Key == keyTimeout {
			rep.Key = keyUnreachable
		}
		return rep
	}
	// 1. The token.
	if secret == "" {
		return stop(1, fail(keyNoSecret))
	}
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()
	r, err := a.session(h, s, secret)
	if err != nil {
		return stop(1, err)
	}
	if _, err := r.tok.token(ctx); err != nil {
		return stop(1, err)
	}
	// 2. The permissions.
	for _, p := range []struct{ path, perm string }{{"users", permUsers}, {"groups", permGroups}} {
		q := url.Values{"$top": {"1"}, "$select": {"id"}}
		if p.path == "users" {
			q.Set("$select", "id,accountEnabled")
		}
		a, err := r.get(ctx, r.graphURL(p.path, q), false)
		if err == nil {
			err = statusProblem(a.status)
		}
		if err != nil {
			if keyOf(err) == keyPermission {
				err = &problemErr{key: keyPermission, permission: p.perm}
			}
			return stop(2, err)
		}
	}
	// 3. Each group: the administrators group first, then the synced ones.
	people, guests := map[string]bool{}, map[string]bool{}
	check := func(id string, admin bool) error {
		info, found, err := r.groupInfo(ctx, id)
		switch {
		case keyOf(err) == keyPermission:
			return &problemErr{key: keyPermission, permission: permGroups}
		case err != nil:
			return err
		case !found:
			return &problemErr{key: keyGroupNotFound, group: id}
		case info.hidden():
			return &problemErr{key: keyGroupHidden, group: id, groupName: info.DisplayName}
		case admin && !AdminGroupClosed(info):
			return &problemErr{key: keyAdminOpen, group: id, groupName: info.DisplayName}
		}
		ids, more, err := r.members(ctx, id, true)
		if err != nil {
			if keyOf(err) == keyPermission {
				return &problemErr{key: keyPermission, permission: permGroups}
			}
			return err
		}
		if admin {
			return nil
		}
		if info.unified() && info.public() {
			rep.Warnings = append(rep.Warnings, TestWarning{Key: keyWarnGroupPublic, Group: GroupRef{ID: id, Name: info.DisplayName}})
		}
		for _, p := range ids {
			// Counted as the sync counts them (snapshot): a guest only
			// with IncludeGuests.
			if !s.IncludeGuests && r.guest(p) {
				guests[p] = true
				continue
			}
			people[p] = true
		}
		rep.PeopleAtLeast = rep.PeopleAtLeast || more
		rep.Groups = append(rep.Groups, TestGroup{ID: id, Name: info.DisplayName, People: len(ids)})
		return nil
	}
	if s.AdminGroup != "" {
		if err := check(s.AdminGroup, true); err != nil {
			return stop(3, err)
		}
	}
	for _, id := range s.Groups {
		if err := check(id, false); err != nil {
			return stop(3, err)
		}
	}
	rep.People, rep.GuestsSkipped = len(people), len(guests)
	// 4. The sso addon, through which people sign in.
	ep, _, _ := a.resolve(s.Cloud)
	want := ep.IssuerOf(s.TenantID)
	if key := ssoProblem(ctx, h, want); key != "" {
		rep.Step, rep.Key = 4, key
		if key == keySSOOtherTenant {
			rep.Issuer = want
		}
		return rep
	}
	rep.OK = true
	return rep
}

// ssoProblem is what step 4 finds wrong with the sso addon, "" for
// nothing: it must be added, set for this tenant's issuer (exactly), and
// ask the "profile" scope (the oid comes with it).
func ssoProblem(ctx context.Context, h addon.Host, issuer string) string {
	dir, err := h.Directory()
	if err != nil {
		return keySSOMissing
	}
	reader, ok := dir.(addon.SSOStatusReader)
	if !ok {
		return keySSOMissing
	}
	st, err := reader.SSOStatus(ctx)
	switch {
	case err != nil || !st.Added || st.Issuer == "":
		return keySSOMissing
	case st.Issuer != issuer:
		return keySSOOtherTenant
	case !st.Profile:
		return keySSONoProfile
	}
	return ""
}

// Test tries settings for real, with the stored secret when it was given
// for them (addon.Configurable). The core's generic test reaches it; the
// screens use POST /addons/entra/test, which says more.
func (a *Addon) Test(ctx context.Context, settings json.RawMessage) error {
	s, err := ParseSettings(settings)
	if err != nil {
		return err
	}
	h, _, err := a.running()
	if err != nil {
		return err
	}
	secret, err := readSecret(ctx, h, s, false)
	if err != nil && !errors.Is(err, errNoSecret) {
		return err
	}
	rep := a.test(ctx, h, s, secret)
	if rep.OK {
		return nil
	}
	field := map[int]string{1: "clientId", 2: "clientId", 3: "groups", 4: "tenantId"}[rep.Step]
	switch {
	case rep.Key == keyTenantUnknown:
		field = "tenantId"
	case rep.Step == 3 && rep.Group != nil && rep.Group.ID == s.AdminGroup:
		field = "adminGroup"
	}
	return &addon.FieldError{Field: field, Key: rep.Key}
}
