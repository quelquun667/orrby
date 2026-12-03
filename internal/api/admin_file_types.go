package api

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

// Administration > Quotas and filtering, the file type rules (#274): GET
// and PUT /admin/file-types (FileTypeRule in types.ts). The decision itself
// is quota.FileTypeAllowed; checkFileType (admin_quotas.go) applies it.

type fileTypeRuleJSON struct {
	ID        int64  `json:"id"`
	Scope     string `json:"scope"`
	GroupID   *int64 `json:"groupId"`
	SpaceID   *int64 `json:"spaceId"`
	Kind      string `json:"kind"`
	Pattern   string `json:"pattern"`
	Effect    string `json:"effect"`
	CreatedAt string `json:"createdAt"`
}

type fileTypeRuleInput struct {
	Scope   string `json:"scope"`
	GroupID *int64 `json:"groupId"`
	SpaceID *int64 `json:"spaceId"`
	Kind    string `json:"kind"`
	Pattern string `json:"pattern"`
	Effect  string `json:"effect"`
}

// ruleKey is a rule's place and pattern: one rule per key (00032).
type ruleKey struct {
	scope         string
	group, space  int64
	kind, pattern string
}

func toFileTypeRuleJSON(r store.FileTypeRule) fileTypeRuleJSON {
	j := fileTypeRuleJSON{ID: r.ID, Scope: r.Scope, Kind: r.Kind, Pattern: r.Pattern, Effect: r.Effect,
		CreatedAt: isoTime(r.CreatedAt)}
	if r.GroupID.Valid {
		j.GroupID = &r.GroupID.Int64
	}
	if r.SpaceID.Valid {
		j.SpaceID = &r.SpaceID.Int64
	}
	return j
}

func (s *Server) getAdminFileTypes(w http.ResponseWriter, r *http.Request) {
	rows, err := s.q.ListFileTypeRules(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	rules := make([]fileTypeRuleJSON, 0, len(rows))
	for _, row := range rows {
		rules = append(rules, toFileTypeRuleJSON(row))
	}
	// refused30d counts the uploads the rules refused (upload.refused, #277).
	_, refused, err := s.refusedUploads30d(r.Context())
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "refused30d": refused})
}

// putAdminFileTypes replaces the whole list: rules missing from it are
// deleted, new ones created, unchanged ones kept (with their date).
func (s *Server) putAdminFileTypes(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rules []fileTypeRuleInput `json:"rules"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	ctx := r.Context()
	fields := map[string]string{}
	wanted := map[ruleKey]string{} // key: effect
	var order []ruleKey
	for i, in := range req.Rules {
		at := "rules." + strconv.Itoa(i) + "."
		k, code, field, err := s.checkRuleInput(r, in)
		if err != nil {
			s.internalError(w, r, err)
			return
		}
		if code != "" {
			fields[at+field] = code
			continue
		}
		if _, dup := wanted[k]; dup {
			fields[at+"pattern"] = auth.FieldTaken
			continue
		}
		wanted[k] = in.Effect
		order = append(order, k)
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	err := s.withTx(ctx, func(q *store.Queries) error {
		have, err := q.ListFileTypeRules(ctx)
		if err != nil {
			return err
		}
		kept := map[ruleKey]bool{}
		for _, h := range have {
			k := ruleKey{h.Scope, h.GroupID.Int64, h.SpaceID.Int64, h.Kind, h.Pattern}
			if effect, ok := wanted[k]; ok && effect == h.Effect {
				kept[k] = true
				continue
			}
			if err := s.audit(ctx, q, r, fileTypeEvent(audit.FileTypeRemove, h.Scope, h.Kind, h.Pattern, h.Effect)); err != nil { // #277
				return err
			}
			if _, err := q.DeleteFileTypeRule(ctx, h.ID); err != nil {
				return fmt.Errorf("delete file type rule %d: %w", h.ID, err)
			}
		}
		now := s.now().Unix()
		for _, k := range order {
			if kept[k] {
				continue
			}
			p := store.CreateFileTypeRuleParams{Scope: k.scope, Kind: k.kind, Pattern: k.pattern, Effect: wanted[k], CreatedAt: now}
			if k.group != 0 {
				p.GroupID = sql.NullInt64{Int64: k.group, Valid: true}
			}
			if k.space != 0 {
				p.SpaceID = sql.NullInt64{Int64: k.space, Valid: true}
			}
			if err := s.audit(ctx, q, r, fileTypeEvent(audit.FileTypeAdd, k.scope, k.kind, k.pattern, wanted[k])); err != nil { // #277
				return err
			}
			if _, err := q.CreateFileTypeRule(ctx, p); err != nil {
				return fmt.Errorf("create file type rule: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.getAdminFileTypes(w, r)
}

// checkRuleInput checks one rule of the list: its key, or the field code
// and the field it names.
func (s *Server) checkRuleInput(r *http.Request, in fileTypeRuleInput) (ruleKey, string, string, error) {
	k := ruleKey{scope: in.Scope, kind: in.Kind}
	switch in.Effect {
	case quota.EffectAllow, quota.EffectDeny:
	default:
		return k, auth.FieldInvalid, "effect", nil
	}
	switch in.Kind {
	case quota.KindExtension, quota.KindMime:
	default:
		return k, auth.FieldInvalid, "kind", nil
	}
	switch in.Scope {
	case quota.ScopeServer:
		if in.GroupID != nil {
			return k, auth.FieldInvalid, "groupId", nil
		}
		if in.SpaceID != nil {
			return k, auth.FieldInvalid, "spaceId", nil
		}
	case quota.ScopeGroup:
		if in.SpaceID != nil {
			return k, auth.FieldInvalid, "spaceId", nil
		}
		if in.GroupID == nil {
			return k, auth.FieldInvalid, "groupId", nil
		}
		if _, err := s.q.GetGroup(r.Context(), *in.GroupID); errors.Is(err, sql.ErrNoRows) {
			return k, auth.FieldInvalid, "groupId", nil
		} else if err != nil {
			return k, "", "", err
		}
		k.group = *in.GroupID
	case quota.ScopeSpace:
		if in.GroupID != nil {
			return k, auth.FieldInvalid, "groupId", nil
		}
		if in.SpaceID == nil {
			return k, auth.FieldInvalid, "spaceId", nil
		}
		sp, err := s.q.GetSpace(r.Context(), *in.SpaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return k, auth.FieldInvalid, "spaceId", nil
		} else if err != nil {
			return k, "", "", err
		}
		if quota.SubjectFor(sp).SpaceID == 0 || sp.DeletedAt.Valid {
			return k, auth.FieldInvalid, "spaceId", nil
		}
		k.space = sp.ID
	default:
		return k, auth.FieldInvalid, "scope", nil
	}
	p, code := quota.NormalPattern(in.Kind, in.Pattern)
	if code != "" {
		return k, code, "pattern", nil
	}
	k.pattern = p
	return k, "", "", nil
}
