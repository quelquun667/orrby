package control

// orrby backup --out <file> [--passphrase-file <file> | --no-passphrase]:
// the running Orrby writes a backup of the whole server to file (issue
// #23), asked through the socket; the command prints its progress, then a
// summary. --no-passphrase writes it without one: never a question, a
// warning on stderr.
//
// orrby backup check --in <file> [--passphrase-file <file>]: reads and
// checks a whole backup, without a server and writing nothing. The file's
// header says first whether it has a passphrase: none is asked for a
// backup without one.
//
// The passphrase is read, in this order, from --passphrase-file, from
// ORRBY_BACKUP_PASSPHRASE, or asked twice at the terminal without echo
// (once for check). It is never an argument: a command line is seen by
// every user of the machine (ps) and kept by the shell's history.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/quelquun667/orrby/internal/serverbackup"
	"github.com/quelquun667/orrby/internal/storage"
)

// OpBackup asks the running Orrby to write a backup of the server to
// Request.Out with Request.Passphrase. The answer is a series of
// Responses: each with Progress, then a last one with Done or Error.
const OpBackup = "backup"

// opBackupCheck is `orrby backup check`, run by the command alone.
const opBackupCheck = "backup_check"

// BackupPassphraseEnv is the variable the passphrase may come from.
const BackupPassphraseEnv = "ORRBY_BACKUP_PASSPHRASE" //nolint:gosec // G101: the name of a variable

// maxPassphraseFile bounds --passphrase-file.
const maxPassphraseFile = 4096

// backupAnswerWait bounds the wait between two lines of the server.
const backupAnswerWait = 15 * time.Minute

// parseBackup reads the arguments after "backup".
func parseBackup(args []string) (command, error) {
	c := command{op: OpBackup}
	if len(args) > 0 && args[0] == "check" {
		c.op, args = opBackupCheck, args[1:]
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(a, "=")
		valueOf := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", usageError{key: "flag_value", args: []any{name}}
			}
			i++
			return args[i], nil
		}
		var err error
		switch {
		case a == "-h" || a == "--help":
			c.help = true
		case name == "--out" && c.op == OpBackup && c.out == "":
			c.out, err = valueOf()
		case a == "--no-passphrase" && c.op == OpBackup && !c.noPass:
			c.noPass = true
		case name == "--in" && c.op == opBackupCheck && c.in == "":
			c.in, err = valueOf()
		case name == "--passphrase-file" && c.passFile == "":
			c.passFile, err = valueOf()
		default:
			return command{}, usageError{key: "backup_usage"}
		}
		if err != nil {
			return command{}, err
		}
	}
	if c.help {
		return c, nil
	}
	if (c.op == OpBackup && c.out == "") || (c.op == opBackupCheck && c.in == "") {
		return command{}, usageError{key: "backup_usage"}
	}
	return c, nil
}

// errNoPassphrase: no file, no variable and no terminal to ask at.
var errNoPassphrase = errors.New("no passphrase")

// errPassphraseMismatch: the two answers at the terminal differ.
var errPassphraseMismatch = errors.New("the passphrases differ")

// readBackupPassphrase finds the passphrase: the file, the variable, then
// the terminal (twice when twice). A file's last line end is not part of
// it.
func readBackupPassphrase(c command, env Env, twice bool) (string, error) {
	if c.passFile != "" {
		f, err := os.Open(c.passFile)
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		b, err := io.ReadAll(io.LimitReader(f, maxPassphraseFile+1))
		if err != nil {
			return "", err
		}
		if len(b) > maxPassphraseFile {
			return "", errors.New("the passphrase file is too large")
		}
		p := strings.TrimSuffix(string(b), "\n")
		return strings.TrimSuffix(p, "\r"), nil
	}
	getenv := env.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	if p := getenv(BackupPassphraseEnv); p != "" {
		return p, nil
	}
	if !env.Terminal {
		return "", errNoPassphrase
	}
	read := env.ReadSecret
	if read == nil {
		read = readSecretTerminal
	}
	lang := env.Lang
	p, err := read(bmsg(lang, "passphrase_prompt"))
	if err != nil {
		return "", err
	}
	if twice {
		again, err := read(bmsg(lang, "passphrase_again"))
		if err != nil {
			return "", err
		}
		if again != p {
			return "", errPassphraseMismatch
		}
	}
	return p, nil
}

// runBackupCommand runs `orrby backup` or `orrby backup check`.
func runBackupCommand(c command, path string, env Env, lang string) int {
	if c.op == opBackupCheck {
		return runBackupCheck(c, env, lang)
	}
	if c.noPass {
		getenv := env.Getenv
		if getenv == nil {
			getenv = os.Getenv
		}
		if c.passFile != "" || getenv(BackupPassphraseEnv) != "" {
			_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "no_passphrase_conflict", BackupPassphraseEnv))
			return ExitUsage
		}
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "no_passphrase_warning"))
		return sendBackup(c, path, env, lang, "")
	}
	pass, ok := backupPassphraseOf(c, env, lang, true)
	if !ok {
		return ExitFailed
	}
	return sendBackup(c, path, env, lang, pass)
}

// backupPassphraseOf finds the passphrase and checks its length; false
// once it said why not.
func backupPassphraseOf(c command, env Env, lang string, twice bool) (string, bool) {
	pass, err := readBackupPassphrase(c, env, twice)
	switch {
	case errors.Is(err, errNoPassphrase):
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "passphrase_none", BackupPassphraseEnv))
		return "", false
	case errors.Is(err, errPassphraseMismatch):
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "passphrase_mismatch"))
		return "", false
	case err != nil:
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "passphrase_unreadable", err))
		return "", false
	}
	if len([]rune(strings.TrimSpace(pass))) < serverbackup.MinPassphrase {
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "passphrase_short", serverbackup.MinPassphrase))
		return "", false
	}
	return pass, true
}

// runBackupCheck reads the header of the file first (serverbackup.Protection,
// no key derived): a passphrase is asked only when the backup has one.
func runBackupCheck(c command, env Env, lang string) int {
	// A file that cannot be opened: the passphrase is asked as before, and
	// checkBackup says why it cannot be read.
	prot := serverbackup.ProtectionPassphrase
	if f, err := os.Open(c.in); err == nil { //nolint:gosec // G304: the file the administrator named
		prot, err = serverbackup.Protection(f)
		_ = f.Close()
		if err != nil {
			_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, checkErrorKey(err), err))
			return ExitFailed
		}
	}
	pass := ""
	if prot != serverbackup.ProtectionNone {
		var ok bool
		if pass, ok = backupPassphraseOf(c, env, lang, false); !ok {
			return ExitFailed
		}
	}
	return checkBackup(c.in, pass, env, lang)
}

// checkErrorKey is the message of a backup check's error.
func checkErrorKey(err error) string {
	switch {
	case errors.Is(err, serverbackup.ErrPassphrase):
		return "check_passphrase"
	case errors.Is(err, serverbackup.ErrIncomplete):
		return "check_incomplete"
	case errors.Is(err, serverbackup.ErrTooNew):
		return "check_too_new"
	case errors.Is(err, serverbackup.ErrNotBackup):
		return "check_not_backup"
	}
	return "check_failed"
}

// sendBackup asks the running Orrby for the backup ("" and c.noPass:
// without a passphrase) and prints its progress, then its summary.
func sendBackup(c command, path string, env Env, lang, pass string) int {
	conn, code := dial(path, env, lang)
	if code == ExitNotRunning {
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "not_running"))
		return ExitFailed
	}
	if code != ExitOK {
		return ExitFailed
	}
	defer func() { _ = conn.Close() }()
	//nolint:gosec // G117: the passphrase goes to the local socket only
	if err := json.NewEncoder(conn).Encode(Request{V: Version, Op: OpBackup, Out: c.out, Passphrase: pass, NoPassphrase: c.noPass}); err != nil {
		_, _ = fmt.Fprintln(env.Stderr, msg(lang, "unreachable", path, err))
		return ExitFailed
	}
	dec := json.NewDecoder(conn)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(backupAnswerWait))
		var resp Response
		if err := dec.Decode(&resp); err != nil {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "no_answer"))
			return ExitFailed
		}
		if resp.V != Version {
			_, _ = fmt.Fprintln(env.Stderr, msg(lang, "other_version", Version, resp.V))
			return ExitFailed
		}
		if resp.Lang != "" {
			lang = resp.Lang
		}
		switch {
		case resp.Error != nil:
			_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "failed", resp.Error.Message))
			return ExitFailed
		case resp.Progress != nil:
			_, _ = fmt.Fprintln(env.Stdout, progressLine(lang, *resp.Progress))
		case resp.BackupEnd != nil:
			printSummary(env.Stdout, lang, c.out, resp.BackupManifest, *resp.BackupEnd)
			return ExitOK
		}
	}
}

// checkBackup reads the whole backup at path, writing nothing.
func checkBackup(path, pass string, env Env, lang string) int {
	f, err := os.Open(path) //nolint:gosec // G304: the file the administrator named
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, "open_failed", path, err))
		return ExitFailed
	}
	defer func() { _ = f.Close() }()
	progress, totals := checkProgress(env.Stdout, lang, writesToTerminal(env.Stdout))
	m, end, err := serverbackup.Check(context.Background(), bufio.NewReaderSize(f, 1<<20), pass, progress)
	if err != nil {
		_, _ = fmt.Fprintln(env.Stderr, bmsg(lang, checkErrorKey(err), err))
		return ExitFailed
	}
	printSummary(env.Stdout, lang, path, &m, end)
	if line := filesLineText(lang, m); line != "" {
		_, _ = fmt.Fprintln(env.Stdout, line)
	}
	totals()
	_, _ = fmt.Fprintln(env.Stdout, bmsg(lang, "check_ok"))
	return ExitOK
}

// checkProgress is the progress of orrby backup check on w. At a terminal,
// a line at most every 2 seconds, as the check goes. Elsewhere (a log, a
// pipe) none as it goes: a line such as "4 of 5" read later, before the
// verdict, looks like a file missing (#142); totals then writes one line
// of the totals: what the check read, of what the manifest counts. The two
// differ only when an object went missing while the backup was written,
// which the summary's line of the missing objects explains above it. At a
// terminal totals writes nothing.
func checkProgress(w io.Writer, lang string, terminal bool) (progress func(serverbackup.Progress), totals func()) {
	var last time.Time
	var final serverbackup.Progress
	seen := false
	progress = func(p serverbackup.Progress) {
		if p.Step == serverbackup.StepObjects {
			final, seen = p, true
		}
		if !terminal {
			return
		}
		if now := time.Now(); now.Sub(last) >= 2*time.Second {
			last = now
			_, _ = fmt.Fprintln(w, progressLine(lang, p))
		}
	}
	totals = func() {
		if terminal || !seen {
			return
		}
		_, _ = fmt.Fprintln(w, bmsg(lang, "progress_objects", final.ObjectsDone, final.ObjectsTotal, final.BytesDone, final.BytesTotal))
	}
	return progress, totals
}

// writesToTerminal reports whether w is a character device (a terminal).
func writesToTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// filesLineKeys are the texts of serverbackup.FilesLine.
var filesLineKeys = map[string]string{
	serverbackup.FilesLineClearBefore:     "files_clear_before",
	serverbackup.FilesLineEncryptedAfter:  "files_encrypted_after",
	serverbackup.FilesLineClearOnThisDisk: "files_clear_on_disk",
}

// filesLineText is the line about the files' encryption of a backup checked
// alone (V5): the server it goes to is not known, so the restore is taken
// to the same kind of storage as the backup's, on a server whose state is
// unknown. "" when there is nothing to say.
func filesLineText(lang string, m serverbackup.Manifest) string {
	line := serverbackup.FilesLine(m, m.Storage.Kind != storage.KindS3, "")
	if key, ok := filesLineKeys[line]; ok {
		return bmsg(lang, key)
	}
	return line
}

func progressLine(lang string, p serverbackup.Progress) string {
	if p.Step == serverbackup.StepObjects {
		return bmsg(lang, "progress_objects", p.ObjectsDone, p.ObjectsTotal, p.BytesDone, p.BytesTotal)
	}
	return bmsg(lang, "progress_step", p.Step)
}

func printSummary(w io.Writer, lang, file string, m *serverbackup.Manifest, end serverbackup.End) {
	_, _ = fmt.Fprintln(w, bmsg(lang, "summary_file", file))
	if m != nil {
		_, _ = fmt.Fprintln(w, bmsg(lang, "summary_manifest", m.OrrbyVersion, m.Schema,
			m.CreatedAt.UTC().Format(time.RFC3339), m.Accounts, m.Spaces, m.Storage.Kind))
		if m.Protection == serverbackup.ProtectionNone {
			_, _ = fmt.Fprintln(w, bmsg(lang, "summary_no_passphrase"))
		}
	}
	_, _ = fmt.Fprintln(w, bmsg(lang, "summary_objects", end.Objects, end.ObjectBytes))
	if end.MissingCount > 0 {
		_, _ = fmt.Fprintln(w, bmsg(lang, "summary_missing", end.MissingCount))
	}
}

// backupMessages are the texts of orrby backup.
//
//nolint:misspell,gosec // French messages; G101: texts about a passphrase, not credentials
var backupMessages = map[string]map[string]string{
	"en": {
		"passphrase_prompt":      "Passphrase of the backup: ",
		"passphrase_again":       "The same passphrase again: ",
		"passphrase_none":        "No passphrase: give --passphrase-file <file>, set %s, or run the command in a terminal. Nothing was written.",
		"passphrase_mismatch":    "The two passphrases differ. Nothing was written.",
		"passphrase_unreadable":  "The passphrase could not be read: %v",
		"passphrase_short":       "The passphrase must have at least %d characters. A short sentence works well.",
		"not_running":            "Orrby is not running: orrby backup asks the running server to write the backup. Start Orrby first.",
		"failed":                 "The backup failed: %s",
		"progress_step":          "Step: %s",
		"progress_objects":       "Files: %d of %d (%d of %d bytes)",
		"summary_file":           "Backup: %s",
		"summary_manifest":       "Orrby %s, schema %d, made %s: %d accounts, %d spaces, storage %s",
		"summary_objects":        "%d objects, %d bytes",
		"summary_missing":        "Warning: %d objects the database names were missing from the storage (listed in the backup's end.json).",
		"open_failed":            "Cannot open %s: %v",
		"check_failed":           "The backup is not valid: %v",
		"check_passphrase":       "The passphrase does not open this backup (%v).",
		"check_incomplete":       "The backup is incomplete: it ends before its closing record (%v).",
		"check_not_backup":       "This is not an Orrby server backup, or one this version cannot read (%v).",
		"check_ok":               "The backup is complete and readable.",
		"files_clear_before":     "Files will be stored in the clear: this backup was made before the files were encrypted.",
		"files_encrypted_after":  "Files will be encrypted in the bucket after the restore.",
		"files_clear_on_disk":    "Files will be stored in the clear on this server's disk.",
		"check_too_new":          "This backup comes from a newer version of Orrby: install that version to read it (%v).",
		"summary_no_passphrase":  "Without a passphrase: anyone who has this file reads everything in it.",
		"no_passphrase_conflict": "--no-passphrase cannot go with --passphrase-file or %s: choose one. Nothing was written.",
		"no_passphrase_warning":  "Warning: this backup has no passphrase. It holds the database and secret.key in the clear: anyone who gets the file reads everything (files, accounts, two-step secrets, S3 keys). Keep it where you would keep your passwords.",
	},
	"fr": {
		"passphrase_prompt":      "Phrase de passe de la sauvegarde : ",
		"passphrase_again":       "La même phrase de passe, encore une fois : ",
		"passphrase_none":        "Aucune phrase de passe : donnez --passphrase-file <fichier>, réglez %s, ou lancez la commande dans un terminal. Rien n’a été écrit.",
		"passphrase_mismatch":    "Les deux phrases de passe diffèrent. Rien n’a été écrit.",
		"passphrase_unreadable":  "Impossible de lire la phrase de passe : %v",
		"passphrase_short":       "La phrase de passe doit compter au moins %d caractères. Une courte phrase convient bien.",
		"not_running":            "Orrby ne tourne pas : orrby backup demande au serveur en marche d’écrire la sauvegarde. Démarrez d’abord Orrby.",
		"failed":                 "La sauvegarde a échoué : %s",
		"progress_step":          "Étape : %s",
		"progress_objects":       "Fichiers : %d sur %d (%d sur %d octets)",
		"summary_file":           "Sauvegarde : %s",
		"summary_manifest":       "Orrby %s, schéma %d, faite le %s : %d comptes, %d espaces, stockage %s",
		"summary_objects":        "%d objets, %d octets",
		"summary_missing":        "Attention : %d objets nommés par la base manquaient au stockage (listés dans le end.json de la sauvegarde).",
		"open_failed":            "Impossible d’ouvrir %s : %v",
		"check_failed":           "La sauvegarde n’est pas valide : %v",
		"check_passphrase":       "La phrase de passe n’ouvre pas cette sauvegarde (%v).",
		"check_incomplete":       "La sauvegarde est incomplète : elle s’arrête avant son enregistrement de fin (%v).",
		"check_not_backup":       "Ce n’est pas une sauvegarde de serveur Orrby, ou cette version ne sait pas la lire (%v).",
		"check_ok":               "La sauvegarde est complète et lisible.",
		"files_clear_before":     "Les fichiers seront rangés en clair : cette sauvegarde date d’avant le chiffrement.",
		"files_encrypted_after":  "Les fichiers seront chiffrés dans le compartiment après la restauration.",
		"files_clear_on_disk":    "Les fichiers seront rangés en clair sur le disque de ce serveur.",
		"check_too_new":          "Cette sauvegarde vient d’une version plus récente d’Orrby : installez cette version pour la lire (%v).",
		"summary_no_passphrase":  "Sans phrase de passe : quiconque a ce fichier lit tout ce qu’il contient.",
		"no_passphrase_conflict": "--no-passphrase ne va pas avec --passphrase-file ni avec %s : choisissez l’un ou l’autre. Rien n’a été écrit.",
		"no_passphrase_warning":  "Attention : cette sauvegarde n’a pas de phrase de passe. Elle contient la base et secret.key en clair : quiconque obtient le fichier lit tout (fichiers, comptes, secrets de double authentification, clés S3). Gardez-la là où vous garderiez vos mots de passe.",
	},
}

// bmsg is a text of orrby backup in lang (English when unknown).
func bmsg(lang, key string, args ...any) string {
	m, ok := backupMessages[lang]
	if !ok {
		m = backupMessages["en"]
	}
	return fmt.Sprintf(m[key], args...)
}
