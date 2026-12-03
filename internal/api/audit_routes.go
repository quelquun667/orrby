package api

// #277: reading the audit log (administrators only, never with an API
// token: every /admin route is), its CSV export and its retention.

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"

	"github.com/quelquun667/orrby/internal/audit"
	"github.com/quelquun667/orrby/internal/auth"
	"github.com/quelquun667/orrby/internal/db/store"
)

// settingAuditRetention is the settings key of the log's retention, in days.
const settingAuditRetention = "audit_retention_days"

// While a lowered retention waits (audit.RetentionDelay), the retention in
// force before it and when it was lowered (Unix seconds); "0" otherwise.
const (
	settingAuditRetentionPrevious  = "audit_retention_previous_days"
	settingAuditRetentionLoweredAt = "audit_retention_lowered_at"
)

const (
	// auditPageSize is a page of GET /admin/audit.
	auditPageSize = 100
	// auditCSVMax bounds an export; auditCSVChunk is a read of it.
	auditCSVMax   = 100_000
	auditCSVChunk = 1000
)

func (s *Server) auditRoutes(r chi.Router) {
	r.Get("/audit", s.listAudit)
	r.Get("/audit.csv", s.exportAudit)
	r.Get("/audit/settings", s.getAuditSettings)
	r.Patch("/audit/settings", s.patchAuditSettings)
}

// auditAreas are the areas of the known actions (the "Kind of action"
// filter).
func auditAreas() []string {
	var areas []string
	for _, a := range audit.Actions {
		if !slices.Contains(areas, a.Area()) {
			areas = append(areas, a.Area())
		}
	}
	return areas
}

// parseAuditDate reads a filter's date: an ISO day (UTC midnight) or an
// RFC 3339 time.
func parseAuditDate(v string) (int64, bool) {
	if t, err := time.Parse("2006-01-02", v); err == nil {
		return t.Unix(), true
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.Unix(), true
	}
	return 0, false
}

// parseAuditFilter reads the filters of GET /admin/audit; fields names
// each one that does not parse.
func parseAuditFilter(v url.Values) (audit.Filter, map[string]string) {
	var f audit.Filter
	fields := map[string]string{}
	id := func(key string) int64 {
		raw := v.Get(key)
		if raw == "" {
			return 0
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			fields[key] = auth.FieldInvalid
			return 0
		}
		return n
	}
	f.ActorID, f.SpaceID, f.Before = id("actor"), id("space"), id("before")
	if a := v.Get("area"); a != "" {
		if !slices.Contains(auditAreas(), a) {
			fields["area"] = auth.FieldInvalid
		}
		f.Area = a
	}
	for key, dst := range map[string]*int64{"from": &f.From, "to": &f.To} {
		if raw := v.Get(key); raw != "" {
			n, ok := parseAuditDate(raw)
			if !ok {
				fields[key] = auth.FieldInvalid
			}
			*dst = n
		}
	}
	if f.From != 0 && f.To != 0 && f.To <= f.From {
		fields["to"] = auth.FieldInvalid
	}
	return f, fields
}

type auditPersonJSON struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type auditTargetJSON struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Label string `json:"label"`
}

// auditEventJSON is AuditEvent of types.ts.
type auditEventJSON struct {
	ID      int64            `json:"id"`
	At      string           `json:"at"`
	Actor   *auditPersonJSON `json:"actor"`
	Action  string           `json:"action"`
	Target  *auditTargetJSON `json:"target"`
	Space   *auditPersonJSON `json:"space"`
	IP      string           `json:"ip"`
	Details json.RawMessage  `json:"details"`
}

func toAuditEventJSON(row store.AuditLog) auditEventJSON {
	j := auditEventJSON{ID: row.ID, At: time.Unix(row.At, 0).UTC().Format(time.RFC3339), Action: row.Action,
		IP: row.Ip, Details: json.RawMessage(row.Details)}
	if row.ActorID.Valid {
		j.Actor = &auditPersonJSON{ID: row.ActorID.Int64, Name: row.ActorName}
	}
	if row.TargetKind != "" {
		j.Target = &auditTargetJSON{Kind: row.TargetKind, ID: row.TargetID, Label: row.TargetLabel}
	}
	if row.SpaceID.Valid {
		j.Space = &auditPersonJSON{ID: row.SpaceID.Int64, Name: row.SpaceName}
	}
	if !json.Valid(j.Details) {
		j.Details = json.RawMessage("{}")
	}
	return j
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) {
	f, fields := parseAuditFilter(r.URL.Query())
	if len(fields) > 0 {
		writeValidation(w, "Some filters are invalid.", fields)
		return
	}
	f.Limit = auditPageSize + 1
	rows, err := audit.List(r.Context(), s.q, f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	var next *int64
	if len(rows) > auditPageSize {
		rows = rows[:auditPageSize]
		id := rows[auditPageSize-1].ID
		next = &id
	}
	events := make([]auditEventJSON, 0, len(rows))
	for _, row := range rows {
		events = append(events, toAuditEventJSON(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events, "nextBefore": next})
}

// csvSafe keeps a field of the export from being read as a formula by a
// spreadsheet: one that starts with =, +, -, @, a tab or a carriage return,
// once its leading spaces are set aside, gets a quote first (OWASP, CSV
// injection).
func csvSafe(v string) string {
	t := strings.TrimLeftFunc(v, func(r rune) bool { return r != '\t' && r != '\r' && unicode.IsSpace(r) })
	if t != "" && strings.ContainsRune("=+-@\t\r", rune(t[0])) {
		return "'" + v
	}
	return v
}

// writeCSVRecord writes rec as one line of the export, every field in
// double quotes (owner's decision, 2026-11-25): a spreadsheet that splits
// on ";" (Excel in French) keeps each field whole, so that "x;=1+1" never
// becomes a formula.
func writeCSVRecord(w *bufio.Writer, rec []string) {
	for i, v := range rec {
		if i > 0 {
			_ = w.WriteByte(',')
		}
		_ = w.WriteByte('"')
		_, _ = w.WriteString(strings.ReplaceAll(v, `"`, `""`))
		_ = w.WriteByte('"')
	}
	_ = w.WriteByte('\n')
}

// auditCSVRecord is one line of the export.
func auditCSVRecord(row store.AuditLog) []string {
	j := toAuditEventJSON(row)
	actorID, actor := "", ""
	if j.Actor != nil {
		actorID, actor = strconv.FormatInt(j.Actor.ID, 10), j.Actor.Name
	}
	kind, targetID, target := "", "", ""
	if j.Target != nil {
		kind, targetID, target = j.Target.Kind, j.Target.ID, j.Target.Label
	}
	spaceID, space := "", ""
	if j.Space != nil {
		spaceID, space = strconv.FormatInt(j.Space.ID, 10), j.Space.Name
	}
	rec := []string{strconv.FormatInt(j.ID, 10), j.At, actorID, actor, j.Action, kind, targetID, target,
		spaceID, space, j.IP, string(j.Details)}
	for i := range rec {
		rec[i] = csvSafe(rec[i])
	}
	return rec
}

var auditCSVHeader = []string{"id", "at", "actor_id", "actor", "action", "target_kind", "target_id", "target",
	"space_id", "space", "ip", "details"}

func (s *Server) exportAudit(w http.ResponseWriter, r *http.Request) {
	f, fields := parseAuditFilter(r.URL.Query())
	if len(fields) > 0 {
		writeValidation(w, "Some filters are invalid.", fields)
		return
	}
	// The first chunk is read before answering, so that an error is a 500.
	f.Limit = auditCSVChunk
	rows, err := audit.List(r.Context(), s.q, f)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="orrby-audit-`+s.now().UTC().Format("2006-01-02")+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	cw := bufio.NewWriter(w)
	writeCSVRecord(cw, auditCSVHeader)
	written := 0
	for len(rows) > 0 && written < auditCSVMax {
		for _, row := range rows {
			if written == auditCSVMax {
				break
			}
			writeCSVRecord(cw, auditCSVRecord(row))
			written++
		}
		if len(rows) < auditCSVChunk {
			break
		}
		f.Before = rows[len(rows)-1].ID
		if rows, err = audit.List(r.Context(), s.q, f); err != nil {
			s.logger.ErrorContext(r.Context(), "audit: export", "error", err.Error())
			break
		}
	}
	_ = cw.Flush()
}

// auditRetention reads the retention (audit.RetentionDays when unset or
// out of bounds, no lowering waiting when its settings are unreadable).
func auditRetention(ctx context.Context, q *store.Queries) (audit.Retention, error) {
	read := func(key string) (int64, bool, error) {
		v, err := q.GetSetting(ctx, key)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil, nil
	}
	ret := audit.Retention{Days: audit.RetentionDays}
	days, ok, err := read(settingAuditRetention)
	if err != nil {
		return ret, err
	}
	if ok && days >= audit.MinRetentionDays && days <= audit.MaxRetentionDays {
		ret.Days = int(days)
	}
	prev, okPrev, err := read(settingAuditRetentionPrevious)
	if err != nil {
		return ret, err
	}
	at, okAt, err := read(settingAuditRetentionLoweredAt)
	if err != nil {
		return ret, err
	}
	if okPrev && okAt && at > 0 && prev > int64(ret.Days) && prev <= audit.MaxRetentionDays {
		ret.Previous, ret.LoweredAt = int(prev), time.Unix(at, 0)
	}
	return ret, nil
}

// auditSettingsJSON is the answer of GET and PATCH /admin/audit/settings:
// the retention asked and, while a lowering waits, the one in force and the
// day the asked one takes effect.
type auditSettingsJSON struct {
	RetentionDays int     `json:"retentionDays"`
	InForceDays   int     `json:"inForceDays"`
	PendingFrom   *string `json:"pendingFrom"`
}

func auditSettingsOf(ret audit.Retention, now time.Time) auditSettingsJSON {
	out := auditSettingsJSON{RetentionDays: ret.Days, InForceDays: ret.InForce(now)}
	if p := ret.Pending(now); !p.IsZero() {
		v := p.UTC().Format(time.RFC3339)
		out.PendingFrom = &v
	}
	return out
}

func (s *Server) getAuditSettings(w http.ResponseWriter, r *http.Request) {
	ret, err := auditRetention(r.Context(), s.q)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, auditSettingsOf(ret, s.now()))
}

func (s *Server) patchAuditSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RetentionDays json.RawMessage `json:"retentionDays"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	// A number, never a number in quotes (jsonWhole takes both).
	days, ok := jsonWhole(req.RetentionDays, audit.MinRetentionDays, audit.MaxRetentionDays)
	if !ok || strings.HasPrefix(strings.TrimSpace(string(req.RetentionDays)), `"`) {
		writeValidation(w, "Some fields are invalid.", map[string]string{"retentionDays": auth.FieldInvalid})
		return
	}
	value := strconv.FormatInt(days, 10)
	now := s.now()
	var ret audit.Retention
	err := s.withTx(r.Context(), func(q *store.Queries) error {
		old, err := auditRetention(r.Context(), q)
		if err != nil {
			return err
		}
		// A lowering waits audit.RetentionDelay (owner's decision,
		// 2026-11-25); the change is logged at once all the same.
		ret = old.Change(int(days), now)
		if err := s.auditSetting(r.Context(), q, r, settingAuditRetention, value, false); err != nil {
			return err
		}
		lowered := "0"
		if !ret.LoweredAt.IsZero() {
			lowered = strconv.FormatInt(ret.LoweredAt.Unix(), 10)
		}
		for _, kv := range [][2]string{
			{settingAuditRetention, value},
			{settingAuditRetentionPrevious, strconv.Itoa(ret.Previous)},
			{settingAuditRetentionLoweredAt, lowered},
		} {
			if err := q.SetSetting(r.Context(), store.SetSettingParams{Key: kv[0], Value: kv[1]}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, auditSettingsOf(ret, now))
}

// purgeAuditLog deletes the lines older than the retention (the hourly
// clean-up).
func (s *Server) purgeAuditLog(ctx context.Context) {
	ret, err := auditRetention(ctx, s.q)
	var n int64
	if err == nil {
		now := s.now()
		n, err = audit.Purge(ctx, s.q, now, ret.InForce(now))
	}
	switch {
	case err != nil && ctx.Err() == nil:
		s.logger.Error("purge the audit log", "error", err.Error())
	case n > 0:
		s.logger.Info("purged the audit log", "count", n)
	}
}
