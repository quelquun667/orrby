package api

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"

	"github.com/quelquun667/orrby/internal/addon"
	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// The password rules of accounts and links (#275), set in Administration >
// Security. The rule itself is auth.CheckPassword; this file reads and
// writes its settings keys.

// passwordRules reads both rules from the settings (a key not there reads as
// its default, the rules of 0.5.0).
func passwordRules(ctx context.Context, q *store.Queries) (auth.PasswordRules, error) {
	settings, err := passwordSettings(ctx, q)
	if err != nil {
		return auth.PasswordRules{}, err
	}
	return auth.RulesFromSettings(settings), nil
}

// passwordSettings reads every password_* settings key.
func passwordSettings(ctx context.Context, q *store.Queries) (map[string]string, error) {
	rows, err := q.ListPasswordSettings(ctx)
	if err != nil {
		return nil, err
	}
	settings := make(map[string]string, len(rows))
	for _, row := range rows {
		settings[row.Key] = row.Value
	}
	return settings, nil
}

// adminPasswordRules is what GET and PATCH /admin/password-rules answer: the
// rules, whether the accounts' rule follows the directory's (#307), the last
// rule read from the directory (null until one was) and whether a directory
// component is added (the case can only be turned on then).
type adminPasswordRules struct {
	auth.PasswordRules
	FollowDirectory    bool                `json:"followDirectory"`
	Directory          *auth.DirectoryRule `json:"directory"`
	DirectoryAvailable bool                `json:"directoryAvailable"`
}

func (s *Server) adminPasswordRules(ctx context.Context, q *store.Queries) (adminPasswordRules, error) {
	settings, err := passwordSettings(ctx, q)
	if err != nil {
		return adminPasswordRules{}, err
	}
	_, available := s.directoryAvailable()
	return adminPasswordRules{PasswordRules: auth.RulesFromSettings(settings), FollowDirectory: auth.FollowFromSettings(settings),
		Directory: auth.DirectoryFromSettings(settings), DirectoryAvailable: available}, nil
}

// directoryAvailable says whether a directory addon that checks passwords
// (ldap) is added, running or not.
func (s *Server) directoryAvailable() (addon.PasswordVerifier, bool) {
	if s.dirAddons == nil {
		return nil, false
	}
	return s.dirAddons.PasswordVerifier()
}

// getAdminPasswordRules answers GET /admin/password-rules.
func (s *Server) getAdminPasswordRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.adminPasswordRules(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

// getPasswordRules answers GET /auth/password-rules (no session needed: the
// setup and the sign-in read it): the rules alone, nothing of the directory.
func (s *Server) getPasswordRules(w http.ResponseWriter, r *http.Request) {
	rules, err := passwordRules(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

// passwordRuleJSON is a rule of PATCH /admin/password-rules: sent whole.
type passwordRuleJSON struct {
	MinLength *int  `json:"minLength"`
	MinKinds  *int  `json:"minKinds"`
	Upper     *bool `json:"upper"`
	Lower     *bool `json:"lower"`
	Digit     *bool `json:"digit"`
	Special   *bool `json:"special"`
}

type patchPasswordRulesRequest struct {
	Accounts        *passwordRuleJSON `json:"accounts"`
	Links           *passwordRuleJSON `json:"links"`
	FlagOutsideRule *bool             `json:"flagOutsideRule"`
	FollowDirectory *bool             `json:"followDirectory"`
}

// applyRulePatch puts a rule sent whole into rule, or gives the field errors
// under prefix ("accounts.minLength": a field missing is required, a length
// outside 8 to 128 invalid).
func applyRulePatch(prefix string, in *passwordRuleJSON, rule *auth.PasswordRule, fields map[string]string) {
	if in == nil {
		return
	}
	for name, v := range map[string]*bool{"upper": in.Upper, "lower": in.Lower, "digit": in.Digit, "special": in.Special} {
		if v == nil {
			fields[prefix+"."+name] = auth.FieldRequired
		}
	}
	if in.MinLength == nil {
		fields[prefix+".minLength"] = auth.FieldRequired
		return
	}
	// A rule sent without minKinds (an older client) keeps its own.
	next := auth.PasswordRule{MinLength: *in.MinLength, MinKinds: rule.MinKinds}
	if in.MinKinds != nil {
		next.MinKinds = *in.MinKinds
	}
	if code := auth.ValidRule(next); code != "" {
		if next.MinLength >= auth.RuleMinLengthLow && next.MinLength <= auth.RuleMinLengthHigh {
			fields[prefix+".minKinds"] = code
		} else {
			fields[prefix+".minLength"] = code
		}
		return
	}
	if in.Upper == nil || in.Lower == nil || in.Digit == nil || in.Special == nil {
		return
	}
	next.Upper, next.Lower, next.Digit, next.Special = *in.Upper, *in.Lower, *in.Digit, *in.Special
	*rule = next
}

// patchPasswordRules answers PATCH /admin/password-rules: the fields sent
// change (a nested rule is sent whole), the others stay; it answers the new
// rules. The rule applies to the passwords set from now on; an older one is
// flagged at its next sign-in, never refused.
//
// While the accounts follow the directory (#307) their rule is the
// directory's: an accounts rule sent then is ignored, and turning the case on
// takes the last rule read at once (when one was read). Turning it on needs a
// directory component to be added (422 followDirectory invalid). The links'
// rule never follows the directory.
func (s *Server) patchPasswordRules(w http.ResponseWriter, r *http.Request) {
	var req patchPasswordRulesRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	var out adminPasswordRules
	fields := map[string]string{}
	err := s.withSQLTx(r.Context(), func(_ *sql.Tx, q *store.Queries) error {
		settings, err := passwordSettings(r.Context(), q)
		if err != nil {
			return err
		}
		rules := auth.RulesFromSettings(settings)
		follow, read := auth.FollowFromSettings(settings), auth.DirectoryFromSettings(settings)
		wasFollowing := follow
		// What each key reads as now, a key not stored included: the
		// journal notes a setting whose effective value changes, not a
		// default written down for the first time.
		effective := rules.Settings()
		effective[auth.SettingFollowDirectory] = boolSetting(wasFollowing)
		if req.FollowDirectory != nil {
			follow = *req.FollowDirectory
		}
		if follow && !wasFollowing {
			if _, available := s.directoryAvailable(); !available {
				fields["followDirectory"] = auth.FieldInvalid
			}
		}
		if !follow {
			applyRulePatch("accounts", req.Accounts, &rules.Accounts, fields)
		} else if read != nil {
			rules.Accounts = auth.RuleFromDirectory(read.MinLength, read.Complex)
		}
		applyRulePatch("links", req.Links, &rules.Links, fields)
		if req.FlagOutsideRule != nil {
			rules.FlagOutsideRule = *req.FlagOutsideRule
		}
		if len(fields) > 0 {
			return &apiError{message: "Some fields are invalid.", fields: fields}
		}
		all := rules.Settings()
		all[auth.SettingFollowDirectory] = boolSetting(follow)
		for key, value := range all {
			if effective[key] != value {
				if err := s.auditSetting(r.Context(), q, r, key, value, false); err != nil { // #277
					return err
				}
			}
			if err := q.SetSetting(r.Context(), store.SetSettingParams{Key: key, Value: value}); err != nil {
				return err
			}
		}
		_, available := s.directoryAvailable()
		out = adminPasswordRules{PasswordRules: rules, FollowDirectory: follow, Directory: read, DirectoryAvailable: available}
		return nil
	})
	if err != nil {
		s.writeTxError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func boolSetting(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// followPasswordPolicy is the directory layer's ReportPasswordPolicy (#307):
// it keeps the rule the directory reports (when it was read too) and, while
// the accounts follow it, makes it the accounts' rule, with a line in the
// journal when that changes it. Not following, nothing else changes.
func (s *Server) followPasswordPolicy(ctx context.Context, p addon.PasswordPolicy) error {
	return s.withTx(ctx, func(q *store.Queries) error {
		settings, err := passwordSettings(ctx, q)
		if err != nil {
			return err
		}
		read := auth.DirectoryRule{MinLength: p.MinLength, Complex: p.Complex, ReadAt: s.now()}
		for key, value := range read.Settings() {
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: key, Value: value}); err != nil {
				return err
			}
		}
		rules := auth.RulesFromSettings(settings)
		next, changed := auth.FollowDirectory(auth.FollowFromSettings(settings), rules.Accounts, p.MinLength, p.Complex)
		if !changed {
			return nil
		}
		old := rules.Accounts
		rules.Accounts = next
		for key, value := range rules.AccountsSettings() {
			if err := q.SetSetting(ctx, store.SetSettingParams{Key: key, Value: value}); err != nil {
				return err
			}
		}
		return s.audit(ctx, q, nil, audit.Event{Action: audit.DirectoryPasswordRule, Details: map[string]any{
			"setting": "accounts_rule", "old": ruleSummary(old), "new": ruleSummary(next)}})
	})
}

// ruleSummary is a rule in a journal line: "min_length=12 min_kinds=3".
func ruleSummary(rule auth.PasswordRule) string {
	return fmt.Sprintf("min_length=%d min_kinds=%d", rule.MinLength, rule.MinKinds)
}
