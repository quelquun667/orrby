package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/quelquun667/orrby/internal/api"
)

// The exit codes of the command.
const (
	ExitOK = 0
	// ExitFailed: refused or failed (nothing changed, or the message says
	// what did).
	ExitFailed = 1
	// ExitUsage: wrong arguments; nothing was sent.
	ExitUsage = 2
	// ExitNotRunning: Orrby is not running.
	ExitNotRunning = 3
)

const (
	// maxConfig bounds the settings of --config.
	maxConfig = 64 << 10
	// dialWait bounds the connection; answerWait the wait for the answer
	// (a change starts addons, each within its 30-second start).
	dialWait   = 5 * time.Second
	answerWait = 15 * time.Minute
)

// Env is what Main takes from the process.
type Env struct {
	// DataDir is the data directory (ORRBY_DATA_DIR), whose run/orrby.sock
	// is asked.
	DataDir        string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	// Terminal: Stdin is a terminal, so the erase prompt can be answered.
	Terminal bool
	// Getenv reads the environment (nil: os.Getenv), and ReadSecret asks
	// a passphrase at the terminal without echo (nil: Stdin's terminal);
	// tests hand their own.
	Getenv     func(string) string
	ReadSecret func(prompt string) (string, error)
	// Lang is the command's own language, used until Orrby answers.
	Lang string
	// Stopped is what the command reads while Orrby is stopped (nil: the
	// list then says that Orrby is not running, and a change is saved
	// without checking the name).
	Stopped Stopped

	// uid replaces the command's effective uid when set (tests).
	uid *uint32
}

// Stopped is what the command reads while Orrby is stopped, without
// locking, migrating or writing its database.
type Stopped interface {
	// List is every component of this build with the state its database
	// kept ("added", "removed", or "" never added or erased).
	List(ctx context.Context) ([]api.AddonRow, error)
	// Known tells whether id is a component of this build.
	Known(id string) bool
}

// command is a parsed command line.
type command struct {
	op, id          string
	user            string
	erase           bool
	confirm, config string
	confirmSet      bool
	configSet       bool
	enable          bool
	help            bool
	// orrby backup: the file written (--out) or checked (--in), and the
	// passphrase's file.
	out, in, passFile string
	// noPass is --no-passphrase (orrby backup --out only).
	noPass bool
	// keyFile is a recovery key file: orrby secrets reset --recovery-key,
	// orrby files-key decrypt --key.
	keyFile string
}

// usageError is a wrong command line: its message key and arguments.
type usageError struct {
	key  string
	args []any
}

func (e usageError) Error() string { return e.key }

// parse reads args (os.Args[1:]); options may come before or after the name.
func parse(args []string) (command, error) {
	var c command
	if len(args) == 0 {
		return c, usageError{key: "unknown_command", args: []any{""}}
	}
	switch args[0] {
	case "-h", "--help", "help":
		c.help = true
		return c, nil
	case OpList, OpInstall, OpUninstall:
		c.op = args[0]
	case "2fa":
		// orrby 2fa reset <name>: nothing else.
		if len(args) == 2 && (args[1] == "-h" || args[1] == "--help") {
			c.help = true
			return c, nil
		}
		if len(args) != 3 || args[1] != "reset" || strings.HasPrefix(args[2], "-") {
			return c, usageError{key: "two_factor_usage"}
		}
		c.op, c.user = OpTwoFactorReset, args[2]
		return c, nil
	case "admin":
		// orrby admin reset-address: nothing else (#95).
		if len(args) >= 2 && args[1] == "reset-address" {
			if len(args) != 2 {
				return c, usageError{key: "address_reset_usage"}
			}
			c.op = OpAddressReset
			return c, nil
		}
		// orrby admin reset-password [--enable] <name>, the option before
		// or after the name: nothing else.
		if len(args) < 3 || len(args) > 4 || args[1] != "reset-password" {
			return c, usageError{key: "password_reset_usage"}
		}
		for _, a := range args[2:] {
			switch {
			case a == "--enable" && !c.enable:
				c.enable = true
			case strings.HasPrefix(a, "-") || c.user != "":
				return command{}, usageError{key: "password_reset_usage"}
			default:
				c.user = a
			}
		}
		if c.user == "" {
			return command{}, usageError{key: "password_reset_usage"}
		}
		c.op = OpPasswordReset
		return c, nil
	case "backup":
		return parseBackup(args[1:])
	case "storage":
		return parseStorage(args[1:])
	case "files-key":
		return parseFilesKey(args[1:])
	case "sync":
		// orrby sync renew: nothing else.
		if len(args) != 2 || args[1] != "renew" {
			return c, usageError{key: "sync_renew_usage"}
		}
		c.op = OpSyncRenew
		return c, nil
	case "secrets":
		// orrby secrets reset [--yes] [--recovery-key <file>]
		if len(args) < 2 || args[1] != "reset" {
			return c, usageError{key: "secrets_reset_usage"}
		}
		for i := 2; i < len(args); i++ {
			name, value, hasValue := strings.Cut(args[i], "=")
			switch {
			case args[i] == "--yes" && !c.confirmSet:
				c.confirmSet = true
			case name == "--recovery-key" && c.keyFile == "" && hasValue && value != "":
				c.keyFile = value
			case args[i] == "--recovery-key" && c.keyFile == "" && i+1 < len(args) && args[i+1] != "":
				i++
				c.keyFile = args[i]
			default:
				return c, usageError{key: "secrets_reset_usage"}
			}
		}
		c.op = OpSecretsReset
		return c, nil
	default:
		return c, usageError{key: "unknown_command", args: []any{args[0]}}
	}
	var names []string
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		name, value, hasValue := strings.Cut(a, "=")
		valueOf := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(rest) {
				return "", usageError{key: "flag_value", args: []any{name}}
			}
			i++
			return rest[i], nil
		}
		var err error
		switch {
		case a == "-h" || a == "--help":
			c.help = true
		case a == "--erase":
			c.erase = true
		case name == "--confirm":
			c.confirm, err = valueOf()
			c.confirmSet = true
		case name == "--config":
			c.config, err = valueOf()
			c.configSet = true
		case a == "-" || !strings.HasPrefix(a, "-"):
			names = append(names, a)
		default:
			return c, usageError{key: "unknown_flag", args: []any{a}}
		}
		if err != nil {
			return c, err
		}
	}
	if c.help {
		return c, nil
	}
	switch {
	case c.op == OpList && len(names) > 0:
		return c, usageError{key: "no_name"}
	case c.op != OpList && len(names) != 1:
		return c, usageError{key: "needs_name", args: []any{c.op}}
	case c.configSet && c.op != OpInstall:
		return c, usageError{key: "config_install"}
	case c.erase && c.op != OpUninstall:
		return c, usageError{key: "erase_uninstall"}
	case c.confirmSet && !c.erase:
		return c, usageError{key: "confirm_erase"}
	}
	if len(names) == 1 {
		c.id = names[0]
	}
	return c, nil
}

// Main runs `orrby <args>` (args is os.Args[1:], not empty) and returns the
// exit code. With Orrby running, the command asks it through the socket;
// stopped, `orrby list` reads its database and `orrby install` or
// `orrby uninstall` saves the change for the next start (pending.go).
func Main(args []string, env Env) int {
	lang := env.Lang
	c, err := parse(args)
	var ue usageError
	if errors.As(err, &ue) {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "bad_usage", msg(lang, ue.key, ue.args...)))
		return ExitUsage
	}
	if c.help {
		_, _ = fmt.Fprint(env.Stdout, msg(lang, "usage"))
		return ExitOK
	}
	if c.op == opFilesKeyDecrypt {
		return decryptFilesKey(c, env, lang)
	}
	req := Request{V: Version, Op: c.op, ID: c.id, Erase: c.erase, Confirm: c.confirm}
	if c.configSet {
		cfg, key, err := readConfig(c.config, env.Stdin)
		if err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, key, c.config, err))
			return ExitUsage
		}
		req.Config = cfg
	}
	path := SocketPath(env.DataDir)
	if n, limit, tooLong := PathTooLong(path); tooLong {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "path_too_long", path, n, limit))
		return ExitFailed
	}
	if c.op == OpTwoFactorReset {
		return resetTwoFactor(c, path, env, lang)
	}
	if c.op == OpBackup || c.op == opBackupCheck {
		return runBackupCommand(c, path, env, lang)
	}
	if c.op == OpStorageStatus || c.op == OpStorageCancel {
		return runStorageCommand(c, path, env, lang)
	}
	if c.op == OpFilesKeyExport || c.op == OpFilesKeyImport {
		return runFilesKeyCommand(c, path, env, lang)
	}
	if c.op == OpPasswordReset || c.op == OpSecretsReset || c.op == OpSyncRenew || c.op == OpAddressReset {
		return resetAccess(c, path, env, lang)
	}
	if c.op == OpList {
		resp, code := call(path, req, env, lang)
		if code == ExitNotRunning {
			// Read the database as a stopped Orrby's only once the lock
			// says so (a running Orrby keeps it shared).
			conn, unlock, lcode := lockOrConnect(path, env, lang)
			switch {
			case conn != nil:
				resp, code = exchange(conn, path, req, env, lang)
			case unlock != nil:
				defer unlock()
				return listStopped(env, lang)
			default:
				return lcode
			}
		}
		if code != ExitOK {
			return code
		}
		return report(c, resp, env)
	}
	if c.erase {
		if !c.confirmSet && !env.Terminal {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "erase_needs_confirm", c.id))
			return ExitUsage
		}
		// What the erase deletes, as the page's dialog shows it, before the
		// name is asked (and with --confirm too).
		var code int
		// The state counted goes with the erase: the registry refuses it if
		// the component was added or removed since (CodeChanged).
		var seen counted
		if lang, seen, code = showImpact(path, c.id, env, lang); code != ExitOK {
			return code
		}
		req.From, req.AddedAt = seen.from, seen.addedAt
		// Nothing left to erase: refused now, before the name is asked, as
		// the registry would refuse it.
		if seen.noData {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "no_data", c.id))
			return ExitFailed
		}
		if !c.confirmSet {
			_, _ = fmt.Fprint(env.Stderr, msg(lang, "erase_prompt", c.id))
			line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
			req.Confirm = strings.TrimRight(line, "\r\n")
		}
	}
	return change(c, req, env, lang)
}

// resetTwoFactor runs `orrby 2fa reset <name>`: only the running Orrby does
// it (nothing is saved for a start).
func resetTwoFactor(c command, path string, env Env, lang string) int {
	resp, code := call(path, Request{V: Version, Op: OpTwoFactorReset, User: c.user}, env, lang)
	if code == ExitNotRunning {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "not_running", path))
	}
	if code != ExitOK {
		return code
	}
	_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "two_factor_reset", c.user))
	return ExitOK
}

// resetAccess runs `orrby admin reset-password <name>`, `orrby secrets
// reset`, `orrby sync renew` and `orrby admin reset-address`: only the
// running Orrby does them. The second erases every secret: it asks to type
// "reset" in a terminal, and needs --yes otherwise.
func resetAccess(c command, path string, env Env, lang string) int {
	req := Request{V: Version, Op: c.op, User: c.user, Enable: c.enable}
	if c.keyFile != "" {
		// Read before anything is asked: a file that cannot be read stops
		// the reset here.
		text, err := readRecoveryFile(c.keyFile, env.Stdin)
		if err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "recovery_key_unreadable", c.keyFile, err))
			return ExitFailed
		}
		req.RecoveryKey = text
	}
	if c.op == OpSecretsReset && !c.confirmSet {
		if !env.Terminal {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "secrets_reset_needs_yes"))
			return ExitUsage
		}
		_, _ = fmt.Fprint(env.Stderr, msg(lang, "secrets_reset_prompt"))
		line, _ := bufio.NewReader(env.Stdin).ReadString('\n')
		if strings.TrimRight(line, "\r\n") != "reset" {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "secrets_reset_cancelled"))
			return ExitFailed
		}
	}
	resp, code := call(path, req, env, lang)
	if code == ExitNotRunning {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "not_running", path))
	}
	if code != ExitOK {
		return code
	}
	if c.op == OpSecretsReset {
		_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "secrets_reset", resp.Backup))
		if resp.KeyKept {
			_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "files_key_kept"))
		}
		return ExitOK
	}
	if c.op == OpSyncRenew {
		_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "sync_renewed"))
		return ExitOK
	}
	if c.op == OpAddressReset {
		if resp.Old != "" {
			_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "address_reset", resp.Old))
		} else {
			_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "address_reset_none"))
		}
		if resp.Env != "" {
			_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "address_reset_env", resp.Env))
		}
		return ExitOK
	}
	if resp.Enabled {
		_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "password_reset_enabled", c.user))
	}
	_, _ = fmt.Fprintln(env.Stdout, msg(resp.Lang, "password_reset", c.user, resp.Password))
	return ExitOK
}

// change sends an install or an uninstall to the running Orrby, or saves it
// for the next start when nothing answers. The lock of the pending changes
// is held while the socket is tried and the change saved: a starting Orrby
// holds it until its socket listens, so the change is never saved after
// the start read the file.
func change(c command, req Request, env Env, lang string) int {
	path := SocketPath(env.DataDir)
	conn, code := dial(path, env, lang)
	if code == ExitNotRunning {
		var unlock func()
		conn, unlock, code = lockOrConnect(path, env, lang)
		if unlock != nil {
			defer unlock()
			return saveForStart(c, req, env, lang)
		}
	}
	if conn == nil {
		return code
	}
	resp, code := exchange(conn, path, req, env, lang)
	if code != ExitOK {
		return code
	}
	return report(c, resp, env)
}

// lockOrConnect follows a socket that did not answer: it takes the lock of
// the pending changes (Orrby stopped: unlock, never nil then), or connects
// once Orrby answers (conn), or prints why neither and returns the exit
// code: a start that holds the lock too long, or an Orrby that runs (its
// lock held shared) without its socket.
func lockOrConnect(path string, env Env, lang string) (conn net.Conn, unlock func(), code int) {
	unlock, err := lockOrAnswer(env.DataDir, lockWait, func() bool {
		c, code := dial(path, Env{Stderr: io.Discard}, lang)
		if code == ExitOK {
			conn = c
			return true
		}
		return false
	})
	switch {
	case err == nil:
		// Taken: a start that ran meanwhile listens now, and answers.
		c, code := dial(path, env, lang)
		switch code {
		case ExitOK:
			unlock()
			return c, nil, ExitOK
		case ExitNotRunning:
			return nil, unlock, ExitOK
		default:
			unlock()
			return nil, nil, code
		}
	case errors.Is(err, errAnswered):
		return conn, nil, ExitOK
	case errors.Is(err, os.ErrNotExist):
		// No data directory: nothing answers, and saving says why.
		return nil, func() {}, ExitOK
	case errors.Is(err, errRunning):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "no_socket", path))
		return nil, nil, ExitFailed
	case errors.Is(err, errLockTimeout):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "starting"))
		return nil, nil, ExitNotRunning
	case errors.Is(err, os.ErrPermission):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "denied", env.DataDir))
		return nil, nil, ExitFailed
	default:
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "pending_failed", PendingPath(env.DataDir), err))
		return nil, nil, ExitFailed
	}
}

// saveForStart saves the change for the next start (Orrby is stopped). The
// checks the command can make without Orrby come first: a component of
// this build, no settings, the name typed for an erase; the start makes
// the registry's own.
func saveForStart(c command, req Request, env Env, lang string) int {
	switch {
	case env.Stopped != nil && !env.Stopped.Known(c.id):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "not_found", c.id))
		return ExitFailed
	case c.configSet:
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "config_stopped"))
		return ExitFailed
	case c.erase && req.Confirm != c.id:
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "confirm_mismatch", c.id))
		return ExitFailed
	}
	uid := uint32(os.Geteuid()) //nolint:gosec // a uid is never negative
	if env.uid != nil {
		uid = *env.uid
	}
	ch := PendingChange{Op: c.op, ID: c.id, Erase: c.erase, Confirm: req.Confirm, UID: uid,
		At: time.Now().UTC().Format(time.RFC3339)}
	var err error
	if c.erase {
		// The state counted by a running Orrby, or else the one the
		// database holds now: the start refuses the erase when it differs.
		ch.From, ch.AddedAt = req.From, req.AddedAt
		if ch.From == "" {
			ch.From, ch.AddedAt, err = storedFrom(env, c.id)
		}
	}
	if err == nil {
		err = savePending(env.DataDir, ch)
	}
	var forbidden *pendingForbidden
	var unreadable *pendingUnreadable
	switch {
	case err == nil:
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "saved_pending"))
		return ExitOK
	case errors.As(err, &forbidden):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "pending_forbidden", forbidden.owner, env.DataDir, forbidden.uid))
	case errors.As(err, &unreadable):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "pending_unreadable", PendingPath(env.DataDir), unreadable.err))
	case errors.Is(err, errPendingFull):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "pending_full", maxPending))
	case errors.Is(err, errInstallWaiting):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "erase_after_install", c.id))
	default:
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "pending_failed", PendingPath(env.DataDir), err))
	}
	return ExitFailed
}

// counted is what the running Orrby said with the counts of an erase: the
// component's state (Request.From) and added_at (Request.AddedAt), and
// noData when nothing of it is left to erase (Response.NoData).
type counted struct {
	from, addedAt string
	noData        bool
}

// showImpact prints what erasing id deletes (the running Orrby counts it),
// or that the start will count it; it returns the language to go on in,
// and the component's state when it was counted (empty when Orrby is
// stopped: saveForStart reads it then).
func showImpact(path, id string, env Env, lang string) (newLang string, seen counted, code int) {
	resp, code := call(path, Request{V: Version, Op: OpImpact, ID: id}, env, lang)
	switch code {
	case ExitOK:
	case ExitNotRunning:
		if runningWithoutSocket(env.DataDir) {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "no_socket", path))
			return lang, counted{}, ExitFailed
		}
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "impact_stopped"))
		return lang, counted{}, ExitOK
	default:
		return lang, counted{}, code
	}
	lang = resp.Lang
	imp := resp.Impact
	if imp == nil {
		imp = &api.AddonImpact{}
	}
	if len(imp.Counts) == 0 {
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "impact_none", id))
	} else {
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "impact_header", id))
		for _, n := range imp.Counts {
			_, _ = fmt.Fprintln(env.Stdout, msg(lang, "impact_count", countLabel(lang, id, n.LabelKey), n.Count))
		}
	}
	for _, w := range imp.Warnings {
		key := "impact_" + strings.TrimPrefix(w, "addons_impact_")
		if _, ok := messages["en"][key]; ok {
			w = msg(lang, key)
		}
		_, _ = fmt.Fprintln(env.Stdout, w)
	}
	return lang, counted{from: resp.From, addedAt: resp.AddedAt, noData: resp.NoData}, ExitOK
}

// errInstallWaiting: an erase saved after an install of the same component
// that waits for the start too, and adds it then: its added_at is the
// start's, unknown now.
var errInstallWaiting = errors.New("an install of the component waits for the start")

// storedFrom is the state, as Request.From names it, and the added_at
// (Request.AddedAt) that the start will find id in when it reaches a change
// saved now: the stopped database's, then each change saved before for id
// (the start applies them first, in order). "" when the database cannot be
// read (no Env.Stopped): the start then refuses the erase. An install saved
// before that adds the component again sets an added_at the command cannot
// know: errInstallWaiting, nothing saved.
func storedFrom(env Env, id string) (from, addedAt string, err error) {
	if env.Stopped == nil {
		return "", "", nil
	}
	rows, err := env.Stopped.List(context.Background())
	if err != nil {
		return "", "", err
	}
	state := ""
	for _, r := range rows {
		if r.ID == id {
			state, addedAt = r.State, r.AddedAt
		}
	}
	saved, err := readPending(env.DataDir)
	if err != nil {
		return "", "", &pendingUnreadable{err: err}
	}
	for _, p := range saved {
		switch {
		case p.ID != id:
		case p.Op == OpInstall && state != "added":
			return "", "", errInstallWaiting
		case p.Op == OpInstall:
		case p.Erase:
			state, addedAt = "", ""
		default:
			state = "removed"
		}
	}
	if state == "added" {
		return api.AddonFromAdded, addedAt, nil
	}
	return api.AddonFromRemoved, addedAt, nil
}

// countLabel names a count of the removal dialog: the core's two in the
// command's words, an addon's own by its key without the prefix (its text
// lives in the web app).
func countLabel(lang, id, key string) string {
	switch key {
	case "addons_impact_links":
		return msg(lang, "impact_links")
	case "addons_impact_secrets":
		return msg(lang, "impact_secrets")
	}
	return strings.ReplaceAll(strings.TrimPrefix(key, "addon_"+id+"_impact_"), "_", " ")
}

// listStopped is `orrby list` while Orrby is stopped: the states its
// database kept (read only, Env.Stopped), then the changes saved for the
// next start.
func listStopped(env Env, lang string) int {
	if env.Stopped == nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "not_running", SocketPath(env.DataDir)))
		return ExitNotRunning
	}
	rows, err := env.Stopped.List(context.Background())
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "list_read", err))
		return ExitFailed
	}
	_, _ = fmt.Fprintln(env.Stderr, msg(lang, "list_stopped"))
	printRows(env.Stdout, lang, rows)
	pending, err := readPending(env.DataDir)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "pending_unreadable_list", PendingPath(env.DataDir), err))
		return ExitFailed
	}
	if len(pending) > 0 {
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "pending_header"))
		for _, p := range pending {
			_, _ = fmt.Fprintln(env.Stdout, msg(lang, "pending_row", p.String(), p.UID, p.At))
		}
	}
	return ExitOK
}

// readConfig reads the settings of --config from a file, or from stdin for
// "-": a JSON object of at most maxConfig bytes. On an error, key is the
// message to print.
func readConfig(path string, stdin io.Reader) (json.RawMessage, string, error) {
	r := stdin
	if path != "-" {
		f, err := os.Open(path) //nolint:gosec // the admin's own file, read with the admin's rights
		if err != nil {
			return nil, "config_read", err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	b, err := io.ReadAll(io.LimitReader(r, maxConfig+1))
	if err != nil {
		return nil, "config_read", err
	}
	if len(b) > maxConfig {
		return nil, "config_read", fmt.Errorf("over %d bytes", maxConfig)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil || obj == nil {
		return nil, "config_not_object", errors.New("not a JSON object")
	}
	return json.RawMessage(b), "", nil
}

// call sends req to the socket and reads the answer. When nothing answers
// it returns ExitNotRunning and prints nothing (the caller knows what to
// do then); on another failure it prints why and returns the exit code.
func call(path string, req Request, env Env, lang string) (Response, int) {
	conn, code := dial(path, env, lang)
	if code != ExitOK {
		return Response{}, code
	}
	return exchange(conn, path, req, env, lang)
}

// dial connects to the socket: ExitNotRunning, printing nothing, when no
// Orrby answers (no socket, or one left by an Orrby that was killed).
func dial(path string, env Env, lang string) (net.Conn, int) {
	conn, err := (&net.Dialer{Timeout: dialWait}).DialContext(context.Background(), "unix", path)
	if err == nil {
		return conn, ExitOK
	}
	switch {
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return nil, ExitNotRunning
	case errors.Is(err, os.ErrPermission):
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "denied", path))
	default:
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "unreachable", path, err))
	}
	return nil, ExitFailed
}

// exchange sends req on conn, reads the answer and closes conn.
func exchange(conn net.Conn, path string, req Request, env Env, lang string) (Response, int) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(answerWait))
	// A refused caller is answered before its request is read, and the
	// connection closed: the write may then fail (broken pipe) while the
	// answer waits to be read, so the answer is read in any case.
	werr := json.NewEncoder(conn).Encode(req)
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		if werr != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "unreachable", path, werr))
		} else {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "no_answer"))
		}
		return Response{}, ExitFailed
	}
	if resp.V != Version {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "other_version", Version, resp.V))
		return Response{}, ExitFailed
	}
	if resp.Error != nil {
		_, _ = fmt.Fprintln(env.Stderr, errorMessage(resp.Lang, req, resp.Error))
		return Response{}, ExitFailed
	}
	return resp, ExitOK
}

// errorMessage is the message of a refused or failed request.
func errorMessage(lang string, req Request, e *Error) string {
	switch e.Code {
	case CodeForbidden:
		var uid uint32
		if e.UID != nil {
			uid = *e.UID
		}
		return msg(lang, "forbidden", uid)
	case CodeBusy:
		return msg(lang, "busy")
	case CodeAddonBusy:
		return msg(lang, "addon_busy")
	case CodeNotFound:
		return msg(lang, "not_found", req.ID)
	case CodeConfirmMismatch:
		return msg(lang, "confirm_mismatch", req.ID)
	case CodeNoData:
		return msg(lang, "no_data", req.ID)
	case CodeChanged:
		return msg(lang, "changed", req.ID)
	case CodeUnknownTables:
		return msg(lang, "unknown_tables", req.ID)
	case CodeNotConfigurable:
		return msg(lang, "not_configurable", req.ID)
	case CodeConfigUnsupported:
		return msg(lang, "config_unsupported", req.ID)
	case CodeBadVersion:
		return msg(lang, "refused", e.Message)
	case CodeUserNotFound:
		return msg(lang, "user_not_found", req.User)
	case CodeTwoFactorOff:
		return msg(lang, "two_factor_off", req.User)
	case CodeNotLocal:
		return msg(lang, "user_not_local", req.User)
	case CodeUserDisabled:
		return msg(lang, "user_disabled", req.User, req.User)
	case CodeStorageMoveNone:
		return msg(lang, "storage_move_none")
	case CodeMoveBadState:
		return msg(lang, "storage_move_bad_state")
	case CodeStorageMoveRunning:
		return msg(lang, "storage_move_running")
	case CodeFilesEncrypted:
		return msg(lang, "files_encrypted")
	case CodeRecoveryKeyInvalid:
		return msg(lang, "recovery_key_invalid")
	case CodeRecoveryKeyMismatch:
		return msg(lang, "recovery_key_mismatch")
	case CodeFilesKeyNone:
		return msg(lang, "files_key_none")
	case CodeFilesKeyLocked:
		if req.Op == OpFilesKeyImport {
			return msg(lang, "files_key_import_locked")
		}
		return msg(lang, "files_key_locked")
	case CodeChangeFailed:
		var b strings.Builder
		b.WriteString(msg(lang, "failed", e.Failed))
		if e.Done == "" {
			b.WriteString(msg(lang, "failed_nothing"))
		} else {
			b.WriteString(msg(lang, "failed_done", e.Done))
		}
		if e.NotRun != "" {
			b.WriteString(msg(lang, "failed_not_run", e.NotRun))
		}
		if e.Backup != "" {
			b.WriteString(msg(lang, "failed_backup", baseName(e.Backup)))
		}
		return b.String()
	default:
		return msg(lang, "refused", e.Message)
	}
}

// baseName is the last element of a path (the server's, maybe not this
// system's separator).
func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

// stateText is a row's state as the command prints it.
func stateText(lang, state, lastError string) string {
	if state == "error" {
		return msg(lang, "state_error", lastError)
	}
	if _, ok := messages["en"]["state_"+state]; !ok {
		return state
	}
	return msg(lang, "state_"+state)
}

// printRows prints the components as `orrby list` does.
func printRows(w io.Writer, lang string, rows []api.AddonRow) {
	if len(rows) == 0 {
		_, _ = fmt.Fprintln(w, msg(lang, "none"))
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", msg(lang, "col_id"), msg(lang, "col_version"), msg(lang, "col_state"))
	for _, a := range rows {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", a.ID, a.Version, stateText(lang, a.State, a.LastError))
	}
	_ = tw.Flush()
}

// report prints the answer of a request that succeeded.
func report(c command, resp Response, env Env) int {
	lang := resp.Lang
	if c.op == OpList {
		printRows(env.Stdout, lang, resp.Addons)
		return ExitOK
	}
	state, lastError := "", ""
	for _, a := range resp.Addons {
		if a.ID == c.id {
			state, lastError = a.State, a.LastError
		}
	}
	switch {
	case c.op == OpInstall && state == "added":
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "installed", c.id))
	case c.op == OpInstall && state == "waiting_tools":
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "installed_waiting", c.id))
	case c.op == OpInstall && state == "error":
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "installed_error", c.id, lastError))
		return ExitFailed
	case c.op == OpUninstall && state == "removed":
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "removed_kept", c.id, c.id))
	case c.op == OpUninstall && state == "" && c.erase:
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "removed_erased", c.id))
	default:
		_, _ = fmt.Fprintln(env.Stdout, msg(lang, "state_after", c.id, stateText(lang, state, lastError)))
	}
	return ExitOK
}
