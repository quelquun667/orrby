package entra

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
)

// The keys of a failed test or sync (EntraProblem in types.ts).
const (
	keyTenantUnknown   = "entra_tenant_unknown"
	keyAppUnknown      = "entra_app_unknown"
	keySecretWrong     = "entra_secret_wrong"   //nolint:gosec // G101: a message key, not a credential
	keySecretExpired   = "entra_secret_expired" //nolint:gosec // G101: a message key, not a credential
	keyNoSecret        = "entra_no_secret"      //nolint:gosec // G101: a message key, not a credential
	keyUnreachable     = "entra_unreachable"
	keyScopeInvalid    = "entra_scope_invalid"
	keyPermission      = "entra_permission_missing"
	keyGroupNotFound   = "entra_group_not_found"
	keyGroupHidden     = "entra_group_hidden"
	keyAdminMissing    = "entra_admin_group_missing"
	keyAdminOpen       = "entra_admin_group_open"
	keySSOMissing      = "entra_sso_missing"
	keySSOOtherTenant  = "entra_sso_other_tenant"
	keySSONoProfile    = "entra_sso_no_profile"
	keyThrottled       = "entra_throttled"
	keyUnavailable     = "entra_unavailable"
	keyBadNextLink     = "entra_bad_next_link"
	keyTooManyPages    = "entra_too_many_pages"
	keyPageTooLarge    = "entra_page_too_large"
	keyBadAnswer       = "entra_bad_answer"
	keyTooManyPeople   = "entra_too_many_people"
	keyTimeout         = "entra_timeout"
	keyNotConfigured   = "addon_entra_not_configured"
	keyCore            = "addon_entra_core"
	keyWarnGroupPublic = "entra_group_public"
)

// problemErr is every failure of the reader: a key, and the AADSTS code of
// a token error. Its text never holds what Microsoft wrote (A-F2): only
// the key and the code go to the journal, the server's log and the
// screens.
type problemErr struct {
	key  string
	code string
	// group is the group a step 3 failure names; permission the one a 403
	// lacks.
	group      string
	groupName  string
	permission string
}

func (e *problemErr) Error() string {
	if e.code != "" {
		return "entra: " + e.key + " (" + e.code + ")"
	}
	return "entra: " + e.key
}

func fail(key string) error { return &problemErr{key: key} }

// keyOf is the key of err: a problemErr's, entra_timeout for a sync that
// ran out of time, entra_unreachable otherwise.
func keyOf(err error) string {
	var p *problemErr
	switch {
	case err == nil:
		return ""
	case errors.As(err, &p):
		return p.key
	case errors.Is(err, context.DeadlineExceeded):
		return keyTimeout
	case errors.Is(err, ErrTooManyPeople):
		return keyTooManyPeople
	}
	return keyUnreachable
}

// aadstsRE is the only part of Microsoft's text kept: its error code.
var aadstsRE = regexp.MustCompile(`AADSTS[0-9]{5,7}`)

// tokenProblem names a token error after its tries. Microsoft's codes are
// copied from its documentation, not tried on a real tenant. Pure.
func tokenProblem(status int, errorCode, description string) *problemErr {
	code := aadstsRE.FindString(description)
	key := keyBadAnswer
	switch {
	case errorCode == "invalid_client" && code == "AADSTS7000222":
		key = keySecretExpired
	case errorCode == "invalid_client":
		key = keySecretWrong
	case errorCode == "unauthorized_client" || code == "AADSTS700016":
		key = keyAppUnknown
	case errorCode == "invalid_request" && code == "AADSTS90002":
		key = keyTenantUnknown
	case errorCode == "invalid_scope":
		key = keyScopeInvalid
	case status == http.StatusTooManyRequests:
		key = keyThrottled
	case status >= 500:
		key = keyUnavailable
	}
	return &problemErr{key: key, code: code}
}

// tokenSource fetches the application's token by its client credentials,
// through the reader's own client (never http.DefaultClient), and keeps it
// for one sync or one test: nothing outlives them in memory.
type tokenSource struct {
	cfg    clientcredentials.Config
	client *http.Client
	retry  retryPolicy // syncRetry, or interactiveRetry for Test and the search
	wait   func(ctx context.Context, d time.Duration) error
	now    func() time.Time

	// mu makes the parallel requests of a sync wait for one token.
	mu  sync.Mutex
	tok *oauth2.Token
}

func newTokenSource(ep Endpoints, tenant, clientID, secret string, client *http.Client,
	wait func(context.Context, time.Duration) error, now func() time.Time) *tokenSource {
	return &tokenSource{
		cfg: clientcredentials.Config{
			ClientID:     clientID,
			ClientSecret: secret,
			TokenURL:     ep.Login + "/" + tenant + "/oauth2/v2.0/token",
			Scopes:       []string{ep.Scope},
			AuthStyle:    oauth2.AuthStyleInParams,
		},
		client: client, retry: syncRetry, wait: wait, now: now,
	}
}

// token is the access token, fetched again once expired. A failure is a
// problemErr: the RetrieveError, whose text holds Microsoft's answer, is
// never returned as it is.
func (t *tokenSource) token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tok != nil && t.tok.Valid() {
		return t.tok.AccessToken, nil
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, t.client)
	for try := 1; ; try++ {
		tok, err := t.cfg.Token(ctx)
		if err == nil {
			if tok.AccessToken == "" || !strings.EqualFold(tok.Type(), "Bearer") {
				return "", fail(keyBadAnswer)
			}
			t.tok = tok
			return tok.AccessToken, nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		status, header, errorCode, description := http.StatusServiceUnavailable, "", "", ""
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			errorCode, description = re.ErrorCode, re.ErrorDescription
			status = 0
			if re.Response != nil {
				status, header = re.Response.StatusCode, re.Response.Header.Get("Retry-After")
			}
		}
		wait, again := retryAfterWith(t.retry, status, header, try, t.now())
		if !again {
			if re == nil {
				return "", fail(keyUnreachable)
			}
			return "", tokenProblem(status, errorCode, description)
		}
		if err := t.wait(ctx, wait); err != nil {
			return "", err
		}
	}
}
