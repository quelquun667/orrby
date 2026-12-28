package control

// orrby storage status and orrby storage cancel [--yes] (1.10.0): the move
// of the storage as the running Orrby sees it, and its cancel when the page
// cannot be reached. Only the running Orrby answers.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/api"
	"github.com/quelquun667/orrby/internal/serverzone"
)

// StorageMover is the Admin that answers OpStorageStatus and
// OpStorageCancel: the API server's StorageStatus and StorageCancel.
type StorageMover interface {
	StorageStatus(ctx context.Context) (api.StorageMoveStatus, error)
	StorageCancel(ctx context.Context, actor string) (api.StorageMoveStatus, error)
}

// The codes of the refusals of the storage move.
const (
	// CodeStorageMoveNone: orrby storage cancel without a move.
	CodeStorageMoveNone = "storage_move_none"
	// CodeMoveBadState: the move is past what a cancel allows (switched).
	CodeMoveBadState = "move_bad_state"
	// CodeStorageMoveRunning: a backup or a vault reset during a move
	// before its switch.
	CodeStorageMoveRunning = "storage_move_running"
)

// storageOp answers OpStorageStatus and OpStorageCancel.
func (s *Server) storageOp(ctx context.Context, actor string, req Request) Response {
	sm, ok := s.o.Admin.(StorageMover)
	if !ok {
		return Response{Error: &Error{Code: CodeBadRequest, Message: "the storage move is not available"}}
	}
	if req.ID != "" || req.Erase || req.Confirm != "" || len(req.Config) > 0 || req.User != "" || req.Out != "" {
		return Response{Error: &Error{Code: CodeBadRequest, Message: req.Op + " takes nothing"}}
	}
	var st api.StorageMoveStatus
	var err error
	if req.Op == OpStorageStatus {
		st, err = sm.StorageStatus(ctx)
	} else {
		st, err = sm.StorageCancel(ctx, actor)
	}
	switch {
	case err == nil:
		if req.Op == OpStorageCancel {
			s.o.Logger.Warn("control socket: storage move cancelled", "by", actor)
		}
		return Response{Storage: &st, TimeZone: serverZoneName(time.Now())}
	case errors.Is(err, api.ErrStorageMoveNone):
		return Response{Error: &Error{Code: CodeStorageMoveNone, Message: "no storage move to cancel"}}
	case errors.Is(err, api.ErrMoveBadState):
		return Response{Error: &Error{Code: CodeMoveBadState, Message: "the storage move switched already: it cannot be cancelled"}}
	default:
		s.o.Logger.Error("control socket: "+req.Op, "by", actor, "error", err.Error())
		return Response{Error: &Error{Code: CodeInternal, Message: "the storage move could not be read or cancelled (see the server log)"}}
	}
}

// parseStorage parses `orrby storage status` and `orrby storage cancel
// [--yes]`.
func parseStorage(args []string) (command, error) {
	var c command
	switch {
	case len(args) == 1 && args[0] == "status":
		c.op = OpStorageStatus
	case len(args) == 1 && args[0] == "cancel":
		c.op = OpStorageCancel
	case len(args) == 2 && args[0] == "cancel" && args[1] == "--yes":
		c.op, c.confirmSet = OpStorageCancel, true
	default:
		return c, usageError{key: "storage_usage"}
	}
	return c, nil
}

// runStorageCommand runs orrby storage status or cancel. A cancel without
// --yes asks in a terminal, and needs --yes otherwise.
func runStorageCommand(c command, path string, env Env, lang string) int {
	if c.op == OpStorageCancel && !c.confirmSet {
		if !env.Terminal {
			_, _ = fmt.Fprintln(env.Stderr, smsg(lang, "cancel_needs_yes"))
			return ExitUsage
		}
		_, _ = fmt.Fprint(env.Stderr, smsg(lang, "cancel_prompt"))
		line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "o", "oui", "y", "yes":
		default:
			_, _ = fmt.Fprintln(env.Stderr, smsg(lang, "cancel_kept"))
			return ExitFailed
		}
	}
	resp, code := call(path, Request{V: Version, Op: c.op}, env, lang)
	if code == ExitNotRunning {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "not_running", path))
	}
	if code != ExitOK {
		return code
	}
	if resp.Storage == nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(resp.Lang, "no_answer"))
		return ExitFailed
	}
	printStorageStatus(env.Stdout, resp.Lang, *resp.Storage, answerZone(resp.TimeZone))
	return ExitOK
}

// serverZoneName is the IANA name of the server's time zone at now, as
// Response.TimeZone sends it: the zone of the setting, else the machine's
// (its name, or the first of the zones with its changes of time), "" when
// none is known.
func serverZoneName(now time.Time) string {
	if name := serverzone.Current().String(); serverzone.Accepted(name) {
		return name
	}
	m := serverzone.ThisMachine(now)
	if m.Name != "" {
		return m.Name
	}
	if len(m.Candidates) > 0 {
		return m.Candidates[0]
	}
	return ""
}

// answerZone is the zone the command writes the server's dates in: the one
// it sent (Response.TimeZone), else the command's own, as before the server
// sent it.
func answerZone(name string) *time.Location {
	if !serverzone.Accepted(name) {
		return time.Local
	}
	loc, err := serverzone.Resolve(name, serverzone.Machine{})
	if err != nil {
		return time.Local
	}
	return loc
}

// printStorageStatus prints st, one fact a line, in lang.
func printStorageStatus(w io.Writer, lang string, st api.StorageMoveStatus, loc *time.Location) {
	_, _ = fmt.Fprintln(w, smsg(lang, "line_state", storageStateText(lang, st, loc)))
	if st.None {
		return
	}
	_, _ = fmt.Fprintln(w, smsg(lang, "line_from", storageWhere(lang, st.From, st.FromBucket)))
	_, _ = fmt.Fprintln(w, smsg(lang, "line_to", storageWhere(lang, st.To, st.ToBucket)))
	switch st.State {
	case "switched", "old_deleting":
		return
	}
	_, _ = fmt.Fprintln(w, smsg(lang, "line_files", groupDigits(lang, st.DoneObjects), groupDigits(lang, st.TotalObjects)))
	_, _ = fmt.Fprintln(w, smsg(lang, "line_data", sizePair(lang, st.DoneBytes, st.TotalBytes)))
	if st.SecondsLeft >= 0 && (st.State == "copying" || st.State == "catching_up") {
		_, _ = fmt.Fprintln(w, smsg(lang, "line_left", duration(lang, st.SecondsLeft)))
	}
}

// storageStateText is the state in words, with its reason.
func storageStateText(lang string, st api.StorageMoveStatus, loc *time.Location) string {
	if st.None {
		return smsg(lang, "state_none")
	}
	switch st.State {
	case "paused", "failed":
		reason := smsg(lang, "reason_"+st.Reason)
		if st.Reason == "" || reason == "" {
			reason = smsg(lang, "reason_unknown")
		}
		return smsg(lang, "state_"+st.State, reason)
	case "awaiting_approval":
		return smsg(lang, "state_awaiting_approval", groupDigits(lang, st.Problems))
	case "switched":
		day := st.SwitchedAt.In(loc).Format("2006-01-02")
		if lang == "fr" {
			day = st.SwitchedAt.In(loc).Format("02/01/2006")
		}
		return smsg(lang, "state_switched", day, oneSize(lang, st.OldBytes))
	}
	if t := smsg(lang, "state_"+st.State); t != "" {
		return t
	}
	return st.State
}

// storageWhere is a storage in words: the local disk, or S3 with its
// bucket (never the endpoint nor the prefix).
func storageWhere(lang, kind, bucket string) string {
	if kind == "s3" {
		return "S3 (" + bucket + ")"
	}
	return smsg(lang, "local")
}

// groupDigits writes n with its thousands apart: "12,400" in English,
// "12 400" in French.
func groupDigits(lang string, n int64) string {
	sep := ","
	if lang == "fr" {
		sep = " "
	}
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// sizeUnit is the unit of the larger of the sizes: GB, MB or kB (decimal,
// as the page).
func sizeUnit(lang string, n int64) (float64, string) {
	units := []string{"GB", "MB", "kB"}
	if lang == "fr" {
		units = []string{"Go", "Mo", "ko"}
	}
	switch {
	case n >= 1e9:
		return 1e9, units[0]
	case n >= 1e6:
		return 1e6, units[1]
	}
	return 1e3, units[2]
}

func roundIn(n int64, div float64) string {
	return strconv.FormatInt(int64(float64(n)/div+0.5), 10)
}

// sizePair is "31 / 112 GB": both in the unit of the total.
func sizePair(lang string, done, total int64) string {
	div, unit := sizeUnit(lang, total)
	return roundIn(done, div) + " / " + roundIn(total, div) + " " + unit
}

func oneSize(lang string, n int64) string {
	div, unit := sizeUnit(lang, n)
	return roundIn(n, div) + " " + unit
}

// duration is "18 min", "2 h 30 min", "less than a minute".
func duration(lang string, secs int64) string {
	mins := (secs + 59) / 60
	switch {
	case mins <= 1 && secs < 60:
		return smsg(lang, "left_less_than_a_minute")
	case mins < 60:
		return smsg(lang, "left_minutes", mins)
	case mins%60 == 0:
		return smsg(lang, "left_hours", mins/60)
	}
	return smsg(lang, "left_hours_minutes", mins/60, mins%60)
}

// storageMessages are the texts of orrby storage.
//
//nolint:misspell // French messages
var storageMessages = map[string]map[string]string{
	"en": {
		"line_state":              "Storage move: %s",
		"line_from":               "From: %s",
		"line_to":                 "To: %s",
		"line_files":              "Files: %s / %s",
		"line_data":               "Data: %s",
		"line_left":               "Time left: about %s",
		"local":                   "local disk",
		"state_none":              "no storage move",
		"state_copying":           "copying",
		"state_catching_up":       "copying the last files",
		"state_freezing":          "switching",
		"state_paused":            "paused (%s)",
		"state_awaiting_approval": "waiting for your approval (%s files could not be read)",
		"state_failed":            "failed (%s)",
		"state_cancelling":        "cancelling",
		"state_switched":          "done on %s; old storage kept (%s)",
		"state_old_deleting":      "erasing the old storage",
		"reason_admin":            "by an administrator",
		"reason_outage":           "the storage stopped answering",
		"reason_disk_full":        "the disk is full",
		"reason_no_space":         "the disk is full",
		"reason_freeze_timeout":   "long uploads keep the switch from happening",
		"reason_vault_locked":     "the vault is locked",
		"reason_target_refused":   "the new storage refuses a file",
		"reason_target_mismatch":  "the new storage keeps a file short",
		"reason_source_refused":   "the current storage refused to read a file three times",
		"reason_unknown":          "see the server log",
		"left_less_than_a_minute": "less than a minute",
		"left_minutes":            "%d min",
		"left_hours":              "%d h",
		"left_hours_minutes":      "%d h %02d min",
		"cancel_prompt":           "Cancel the storage move? Orrby stays on the old storage. [y/N] ",
		"cancel_needs_yes":        "To cancel the storage move without a terminal, add --yes: orrby storage cancel --yes. Nothing was changed.",
		"cancel_kept":             "Not cancelled: the storage move goes on.",
	},
	"fr": {
		"line_state":              "Changement de stockage : %s",
		"line_from":               "De : %s",
		"line_to":                 "Vers : %s",
		"line_files":              "Fichiers : %s / %s",
		"line_data":               "Données : %s",
		"line_left":               "Temps restant : environ %s",
		"local":                   "disque local",
		"state_none":              "aucun changement de stockage",
		"state_copying":           "copie en cours",
		"state_catching_up":       "rattrapage",
		"state_freezing":          "bascule en cours",
		"state_paused":            "en pause (%s)",
		"state_awaiting_approval": "en attente de votre accord (%s fichiers illisibles)",
		"state_failed":            "échec (%s)",
		"state_cancelling":        "annulation en cours",
		"state_switched":          "terminé le %s ; ancien stockage gardé (%s)",
		"state_old_deleting":      "ancien stockage en cours d’effacement",
		"reason_admin":            "par un administrateur",
		"reason_outage":           "le stockage ne répond plus",
		"reason_disk_full":        "le disque est plein",
		"reason_no_space":         "le disque est plein",
		"reason_freeze_timeout":   "des envois longs empêchent la bascule",
		"reason_vault_locked":     "le coffre est verrouillé",
		"reason_target_refused":   "le nouveau stockage refuse un fichier",
		"reason_target_mismatch":  "le nouveau stockage garde un fichier incomplet",
		"reason_source_refused":   "le stockage actuel a refusé trois fois la lecture d’un fichier",
		"reason_unknown":          "voir le journal du serveur",
		"left_less_than_a_minute": "moins d’une minute",
		"left_minutes":            "%d min",
		"left_hours":              "%d h",
		"left_hours_minutes":      "%d h %02d",
		"cancel_prompt":           "Annuler le changement de stockage ? Orrby reste sur l’ancien stockage. [o/N] ",
		"cancel_needs_yes":        "Pour annuler le changement de stockage sans terminal, ajoutez --yes : orrby storage cancel --yes. Rien n’a été changé.",
		"cancel_kept":             "Pas d’annulation : le changement de stockage continue.",
	},
}

// smsg is a text of orrby storage in lang (English when unknown), "" for
// a key it does not have.
func smsg(lang, key string, args ...any) string {
	m, ok := storageMessages[lang]
	if !ok {
		m = storageMessages["en"]
	}
	t, ok := m[key]
	if !ok {
		return ""
	}
	if len(args) == 0 {
		return t
	}
	return fmt.Sprintf(t, args...)
}
