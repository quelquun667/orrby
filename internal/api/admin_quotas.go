package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
	"github.com/quelquun667/orrby/internal/quota"
)

// Administration > Quotas and filtering, the server's quota defaults
// (#274): GET and PATCH /admin/quotas (QuotaDefaults in types.ts).

type quotaDefaultsJSON struct {
	DefaultBytes *int64 `json:"defaultBytes"`
	AlertPercent int64  `json:"alertPercent"`
	FullMode     string `json:"fullMode"`
}

func toQuotaDefaultsJSON(d quota.Defaults) quotaDefaultsJSON {
	return quotaDefaultsJSON{DefaultBytes: d.DefaultBytes, AlertPercent: d.AlertPercent, FullMode: string(d.Mode)}
}

func (s *Server) getAdminQuotas(w http.ResponseWriter, r *http.Request) {
	d, err := quota.LoadDefaults(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toQuotaDefaultsJSON(d))
}

// patchAdminQuotas changes the fields sent (absent ones keep their value);
// `defaultBytes: null` deletes the setting (no default quota).
func (s *Server) patchAdminQuotas(w http.ResponseWriter, r *http.Request) {
	var req map[string]json.RawMessage
	if !decodeJSON(w, r, &req) {
		return
	}
	type change struct {
		key, value string
		remove     bool
	}
	var changes []change
	fields := map[string]string{}
	for name, raw := range req {
		switch name {
		case "defaultBytes":
			if string(raw) == "null" {
				changes = append(changes, change{key: quota.KeyDefaultBytes, remove: true})
			} else if n, ok := jsonWhole(raw, 0, quota.MaxBytes); ok {
				changes = append(changes, change{key: quota.KeyDefaultBytes, value: strconv.FormatInt(n, 10)})
			} else {
				fields[name] = auth.FieldInvalid
			}
		case "alertPercent":
			if n, ok := jsonWhole(raw, 1, 100); ok {
				changes = append(changes, change{key: quota.KeyAlertPercent, value: strconv.FormatInt(n, 10)})
			} else {
				fields[name] = auth.FieldInvalid
			}
		case "fullMode":
			var m string
			if json.Unmarshal(raw, &m) == nil && quota.ValidMode(m) {
				changes = append(changes, change{key: quota.KeyFullMode, value: m})
			} else {
				fields[name] = auth.FieldInvalid
			}
		default:
			writeError(w, http.StatusBadRequest, "bad_request", "The request body is not valid JSON for this endpoint.")
			return
		}
	}
	if len(fields) > 0 {
		writeValidation(w, "Some fields are invalid.", fields)
		return
	}
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		for _, c := range changes {
			if err := s.auditSetting(r.Context(), q, r, c.key, c.value, c.remove); err != nil { // #277
				return err
			}
			if c.remove {
				if _, err := q.DeleteSetting(r.Context(), c.key); err != nil {
					return fmt.Errorf("delete setting %s: %w", c.key, err)
				}
				continue
			}
			if err := q.SetSetting(r.Context(), store.SetSettingParams{Key: c.key, Value: c.value}); err != nil {
				return fmt.Errorf("set setting %s: %w", c.key, err)
			}
		}
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	s.getAdminQuotas(w, r)
}

// jsonWhole reads raw as a whole JSON number in [lo, hi].
func jsonWhole(raw json.RawMessage, lo, hi int64) (int64, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var n json.Number
	if dec.Decode(&n) != nil {
		return 0, false
	}
	v, err := n.Int64()
	return v, err == nil && v >= lo && v <= hi
}

// errFileTypeBlocked refuses a file whose type a rule of its place refuses
// (FileTypeRule in types.ts).
var errFileTypeBlocked = &apiError{status: http.StatusUnsupportedMediaType, code: "file_type_blocked",
	message: "This type of file is not allowed here."}

// checkFileType refuses (415 file_type_blocked) a file named name in sp
// when a file type rule of its place refuses it (quota.FileTypeAllowed).
// ErrFileTypeBlocked is errFileTypeBlocked for the addons (a file an addon
// saves or derives): it is an ErrDerivedForbidden, which they already know.
var ErrFileTypeBlocked = fmt.Errorf("%w: a file type rule refuses this file here", ErrDerivedForbidden)

// checkFileTypeIn is checkFileType in the space spaceID.
func (s *Server) checkFileTypeIn(ctx context.Context, q *store.Queries, spaceID int64, name string) error {
	sp, err := q.GetSpace(ctx, spaceID)
	if err != nil {
		return fmt.Errorf("file type: get space %d: %w", spaceID, err)
	}
	return s.checkFileType(ctx, q, sp, name)
}

func (s *Server) checkFileType(ctx context.Context, q *store.Queries, sp store.Space, name string) error {
	r, err := quota.CheckName(ctx, q, sp, name)
	if err != nil {
		return err
	}
	if r != nil {
		return errFileTypeBlocked
	}
	return nil
}
