// Package quota decides the quota that applies to a person or a team space,
// where they stand against it, and whether a file type is allowed in a
// place (issue #274). The decisions are pure functions (this file and
// filetypes.go), tested without a database or HTTP; load.go only reads
// their inputs from the store.
//
// Owner's decision, 2026-11-25 (quotas per department): a file of a team
// space counts in the space's quota, never in the uploader's; a group's
// quota is the default of each of its members, not a pool they share.
package quota

import (
	"bytes"
	"encoding/json"
	"math"
)

// Mode is what happens when a quota is full.
type Mode string

const (
	// Block refuses what would go past the limit (413 quota_exceeded).
	Block Mode = "block"
	// Warn lets it through; the owner of the quota is shown "over".
	Warn Mode = "warn"
)

// Source is where an effective limit comes from.
type Source string

const (
	SourceOwn    Source = "own"
	SourceGroup  Source = "group"
	SourceServer Source = "server"
	SourceNone   Source = "none"
)

// State is where a person or a team space stands against their quota.
type State string

const (
	StateOK    State = "ok"
	StateAlert State = "alert"
	StateFull  State = "full"
	StateOver  State = "over"
)

// The server's defaults when no setting is written (00032).
const (
	DefaultAlertPercent = 90
	DefaultMode         = Block
	// MaxBytes is the largest quota the API takes (a JSON number the web
	// reads exactly: 2^53 - 1).
	MaxBytes = 1<<53 - 1
)

// Settings are the quota settings of a person, a group or a team space, as
// stored: nil (or "") means "not set here".
type Settings struct {
	Bytes        *int64
	Unlimited    bool
	AlertPercent *int64
	Mode         Mode
}

// GroupSettings are a group's settings with its id (for the ties).
type GroupSettings struct {
	ID int64
	Settings
}

// Defaults are the server's settings (Administration > Quotas and filtering).
type Defaults struct {
	DefaultBytes *int64
	AlertPercent int64
	Mode         Mode
}

// Effective is the quota that applies. Limit nil: no limit.
type Effective struct {
	Limit        *int64
	Source       Source
	GroupID      int64 // Source group only
	AlertPercent int64
	Mode         Mode
}

// ForPerson is the effective quota of a person: their own setting, else
// their groups (the most generous wins: unlimited, else the largest bytes;
// ties by the softer mode, then the higher alert, then the smaller id, so
// the answer never depends on the order of groups), else the server's
// default, else none. The alert and the mode come from the place that gives
// the limit when it sets them, else from the server.
func ForPerson(own Settings, groups []GroupSettings, d Defaults) Effective {
	d = d.normal()
	switch {
	case own.Unlimited:
		return withSettings(Effective{Source: SourceOwn}, own, d)
	case own.Bytes != nil:
		return withSettings(Effective{Limit: own.Bytes, Source: SourceOwn}, own, d)
	}
	if g, ok := bestGroup(groups, d); ok {
		e := Effective{Source: SourceGroup, GroupID: g.ID}
		if !g.Unlimited {
			e.Limit = g.Bytes
		}
		return withSettings(e, g.Settings, d)
	}
	if d.DefaultBytes != nil {
		return Effective{Limit: d.DefaultBytes, Source: SourceServer, AlertPercent: d.AlertPercent, Mode: d.Mode}
	}
	return Effective{Source: SourceNone, AlertPercent: d.AlertPercent, Mode: d.Mode}
}

// ForSpace is the effective quota of a team space: its own bytes (none: no
// limit of its own, source none), its own alert and mode or the server's.
// A team space never takes the server's default bytes.
func ForSpace(own Settings, d Defaults) Effective {
	d = d.normal()
	e := Effective{Source: SourceNone}
	if own.Bytes != nil {
		e = Effective{Limit: own.Bytes, Source: SourceOwn}
	}
	return withSettings(e, own, d)
}

func (d Defaults) normal() Defaults {
	if d.AlertPercent < 1 || d.AlertPercent > 100 {
		d.AlertPercent = DefaultAlertPercent
	}
	if d.Mode != Block && d.Mode != Warn {
		d.Mode = DefaultMode
	}
	return d
}

func withSettings(e Effective, s Settings, d Defaults) Effective {
	e.AlertPercent, e.Mode = d.AlertPercent, d.Mode
	if s.AlertPercent != nil && *s.AlertPercent >= 1 && *s.AlertPercent <= 100 {
		e.AlertPercent = *s.AlertPercent
	}
	if s.Mode == Block || s.Mode == Warn {
		e.Mode = s.Mode
	}
	return e
}

// bestGroup is the group that gives a person's limit, among those that set
// one (unlimited or bytes).
func bestGroup(groups []GroupSettings, d Defaults) (GroupSettings, bool) {
	var best GroupSettings
	found := false
	for _, g := range groups {
		if !g.Unlimited && g.Bytes == nil {
			continue
		}
		if !found || better(g, best, d) {
			best, found = g, true
		}
	}
	return best, found
}

// better reports whether a gives a better limit than b (decision 18).
func better(a, b GroupSettings, d Defaults) bool {
	if la, lb := groupLimit(a), groupLimit(b); la != lb {
		return la > lb
	}
	ea, eb := withSettings(Effective{}, a.Settings, d), withSettings(Effective{}, b.Settings, d)
	if ea.Mode != eb.Mode {
		return ea.Mode == Warn
	}
	if ea.AlertPercent != eb.AlertPercent {
		return ea.AlertPercent > eb.AlertPercent
	}
	return a.ID < b.ID
}

func groupLimit(g GroupSettings) int64 {
	if g.Unlimited {
		return math.MaxInt64
	}
	return *g.Bytes
}

// State is where used bytes stand against the quota.
func (e Effective) State(used int64) State {
	if e.Limit == nil {
		return StateOK
	}
	limit := *e.Limit
	switch {
	case e.Mode == Block && used >= limit:
		return StateFull
	case e.Mode == Warn && used > limit:
		return StateOver
	case used >= limit || used*100 >= e.AlertPercent*limit:
		return StateAlert
	}
	return StateOK
}

// Allows reports whether size more bytes fit, with used bytes taken and
// pending bytes held by uploads in progress: always without a limit or in
// Warn mode (the space then goes over).
func (e Effective) Allows(used, pending, size int64) bool {
	if e.Limit == nil || e.Mode == Warn {
		return true
	}
	return size >= 0 && used >= 0 && pending >= 0 && size <= *e.Limit-used-pending
}

// Room is what may still be added: limited false without a limit or in
// Warn mode.
func (e Effective) Room(used int64) (left int64, limited bool) {
	if e.Limit == nil || e.Mode == Warn {
		return 0, false
	}
	return max(0, *e.Limit-used), true
}

// The field codes of a refused setting (auth.FieldInvalid's value).
const fieldInvalid = "invalid"

// ParseSettings reads a QuotaSettings JSON object (types.ts) and checks its
// field rules; fields names the refused ones ("bytes", "unlimited",
// "alertPercent", "fullMode", or "" for the whole object). forSpace refuses
// `unlimited` (a team space has no such setting).
func ParseSettings(raw json.RawMessage, forSpace bool) (Settings, map[string]string) {
	var in struct {
		Bytes        *json.Number `json:"bytes"`
		Unlimited    *bool        `json:"unlimited"`
		AlertPercent *json.Number `json:"alertPercent"`
		FullMode     *string      `json:"fullMode"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return Settings{}, map[string]string{"": fieldInvalid}
	}
	var s Settings
	fields := map[string]string{}
	if in.Bytes != nil {
		if n, ok := whole(*in.Bytes, 0, MaxBytes); ok {
			s.Bytes = &n
		} else {
			fields["bytes"] = fieldInvalid
		}
	}
	if in.Unlimited != nil && *in.Unlimited {
		if forSpace || in.Bytes != nil {
			fields["unlimited"] = fieldInvalid
		}
		s.Unlimited = true
	}
	if in.AlertPercent != nil {
		if n, ok := whole(*in.AlertPercent, 1, 100); ok {
			s.AlertPercent = &n
		} else {
			fields["alertPercent"] = fieldInvalid
		}
	}
	if in.FullMode != nil {
		if m := Mode(*in.FullMode); m == Block || m == Warn {
			s.Mode = m
		} else {
			fields["fullMode"] = fieldInvalid
		}
	}
	if len(fields) > 0 {
		return Settings{}, fields
	}
	return s, nil
}

// whole reads n as a whole number in [lo, hi].
func whole(n json.Number, lo, hi int64) (int64, bool) {
	v, err := n.Int64()
	return v, err == nil && v >= lo && v <= hi
}

// ValidMode reports whether m is a mode the settings take.
func ValidMode(m string) bool { return Mode(m) == Block || Mode(m) == Warn }
