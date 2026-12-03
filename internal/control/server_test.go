//go:build linux

package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/quelquun667/orrby/internal/addonhost"
	"github.com/quelquun667/orrby/internal/api"
)

// fakeAdmin is the registry as the socket sees it: CheckChanges refuses
// as the registry does, then each change sets the row's state.
type fakeAdmin struct {
	mu      sync.Mutex
	rows    []api.AddonRow
	actors  []string
	changes [][]api.AddonChange
	// configurable: id → takes settings.
	configurable map[string]bool
	// block, when set, holds Apply until closed; started is closed when it
	// is held.
	block, started chan struct{}
	// fail is returned by Apply when set.
	fail error
}

func newFake() *fakeAdmin {
	return &fakeAdmin{
		rows:         []api.AddonRow{{ID: "sample", Version: "0.1.0"}, {ID: "tasks", Version: "0.2.0"}},
		configurable: map[string]bool{"sample": false, "tasks": true},
	}
}

func (f *fakeAdmin) List(context.Context) ([]api.AddonRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]api.AddonRow(nil), f.rows...), nil
}

func (f *fakeAdmin) Apply(_ context.Context, actor string, changes []api.AddonChange) ([]api.AddonRow, error) {
	f.mu.Lock()
	block, started := f.block, f.started
	f.mu.Unlock()
	if block != nil {
		close(started)
		<-block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	f.changes = append(f.changes, changes)
	if f.fail != nil {
		return nil, f.fail
	}
	plan, err := addonhost.CheckChanges(changes, func(id string) bool { _, ok := f.configurable[id]; return ok })
	if err != nil {
		return nil, err
	}
	for _, c := range plan.Changes {
		for i := range f.rows {
			if f.rows[i].ID == c.ID {
				switch {
				case c.Erase:
					f.rows[i].State = ""
				case c.Remove:
					f.rows[i].State = "removed"
				default:
					f.rows[i].State = "added"
				}
			}
		}
	}
	return append([]api.AddonRow(nil), f.rows...), nil
}

func (f *fakeAdmin) Configurable(id string) (known, configurable bool) {
	c, ok := f.configurable[id]
	return ok, c
}

// set changes the fake under its lock (the server reads it from its own
// goroutines).
func (f *fakeAdmin) set(change func(*fakeAdmin)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(f)
}

func (f *fakeAdmin) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.changes)
}

type served struct {
	dir  string
	srv  *Server
	fake *fakeAdmin
	log  *lockedWriter
}

func serve(t *testing.T, lang string, self *uint32) *served {
	t.Helper()
	s := &served{dir: shortDir(t), fake: newFake(), log: &lockedWriter{w: &bytes.Buffer{}}}
	var err error
	s.srv, err = Start(Options{
		Path: SocketPath(s.dir), Admin: s.fake, Lang: lang, selfUID: self,
		Logger: slog.New(slog.NewTextHandler(s.log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.srv.Close)
	return s
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

// String is what has been written so far, read under the lock: the server's
// goroutine may still be writing.
func (l *lockedWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.String()
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// run is `orrby <args>` against dir, without a terminal unless terminal.
func run(dir, stdin string, terminal bool, args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = Main(args, Env{DataDir: dir, Stdin: strings.NewReader(stdin), Stdout: &out, Stderr: &errOut,
		Terminal: terminal, Lang: "en"})
	return code, out.String(), errOut.String()
}

func TestListInstallUninstallErase(t *testing.T) {
	s := serve(t, "en", nil)
	code, out, _ := run(s.dir, "", false, "list")
	if code != ExitOK || !strings.Contains(out, "COMPONENT") || !strings.Contains(out, "sample     0.1.0    not added") {
		t.Fatalf("list = %d %q", code, out)
	}
	if code, out, errOut := run(s.dir, "", false, "install", "sample"); code != ExitOK || out != "sample added.\n" {
		t.Fatalf("install = %d %q %q", code, out, errOut)
	}
	if code, out, _ := run(s.dir, "", false, "uninstall", "sample"); code != ExitOK || !strings.Contains(out, "its data is kept") {
		t.Fatalf("uninstall = %d %q", code, out)
	}
	if code, out, _ := run(s.dir, "", false, "uninstall", "--erase", "sample", "--confirm=sample"); code != ExitOK || !strings.Contains(out, "data erased") {
		t.Fatalf("uninstall --erase = %d %q", code, out)
	}
	want := fmt.Sprintf("local socket uid=%d", os.Geteuid())
	for _, a := range s.fake.actors {
		if a != want {
			t.Errorf("actor = %q, want %q", a, want)
		}
	}
	got, _ := json.Marshal(s.fake.changes)
	if string(got) != `[[{"id":"sample","action":"add"}],[{"id":"sample","action":"remove"}],[{"id":"sample","action":"remove","data":"erase","confirmName":"sample","from":"removed"}]]` {
		t.Errorf("changes = %s", got)
	}
}

func TestEraseConfirmation(t *testing.T) {
	s := serve(t, "en", nil)
	// Without a terminal and without --confirm: nothing is sent.
	if code, _, errOut := run(s.dir, "sample\n", false, "uninstall", "sample", "--erase"); code != ExitUsage || !strings.Contains(errOut, "--confirm sample") {
		t.Errorf("erase without terminal = %d %q", code, errOut)
	}
	if s.fake.calls() != 0 {
		t.Fatal("an erase without confirmation reached Orrby")
	}
	// Another name: refused by the registry, nothing changed.
	if code, _, errOut := run(s.dir, "", false, "uninstall", "sample", "--erase", "--confirm", "Sample"); code != ExitFailed || !strings.Contains(errOut, "The name typed is not sample") {
		t.Errorf("erase with another name = %d %q", code, errOut)
	}
	// Typed at the prompt.
	code, out, errOut := run(s.dir, "sample\n", true, "uninstall", "sample", "--erase")
	if code != ExitOK || !strings.Contains(errOut, "Type the component's name") || !strings.Contains(out, "data erased") {
		t.Errorf("erase typed = %d %q %q", code, out, errOut)
	}
	if code, _, errOut := run(s.dir, "samp\n", true, "uninstall", "sample", "--erase"); code != ExitFailed || !strings.Contains(errOut, "not sample") {
		t.Errorf("erase mistyped = %d %q", code, errOut)
	}
}

// A caller whose uid is not the server's is refused before its request is
// read, and logged.
func TestOtherUIDRefused(t *testing.T) {
	other := uint32(4242)
	if os.Geteuid() == 4242 || os.Geteuid() == 0 {
		other = 4243
	}
	s := serve(t, "en", &other)
	code, _, errOut := run(s.dir, "", false, "install", "sample")
	if code != ExitFailed || !strings.Contains(errOut, fmt.Sprintf("refuses commands from uid %d", os.Geteuid())) {
		t.Errorf("install from another uid = %d %q", code, errOut)
	}
	if s.fake.calls() != 0 {
		t.Error("a refused caller's change was applied")
	}
	if !strings.Contains(s.log.String(), "command refused") {
		t.Errorf("log = %q, want the refusal", s.log.String())
	}
}

func TestOneCommandAtATime(t *testing.T) {
	s := serve(t, "en", nil)
	block, started := make(chan struct{}), make(chan struct{})
	s.fake.set(func(f *fakeAdmin) { f.block, f.started = block, started })
	first := make(chan int, 1)
	go func() {
		code, _, _ := run(s.dir, "", false, "install", "sample")
		first <- code
	}()
	<-started
	if code, _, errOut := run(s.dir, "", false, "list"); code != ExitFailed || !strings.Contains(errOut, "Another orrby command is running") {
		t.Errorf("second command = %d %q", code, errOut)
	}
	close(block)
	if code := <-first; code != ExitOK {
		t.Errorf("first command = %d", code)
	}
	if code, _, _ := run(s.dir, "", false, "list"); code != ExitOK {
		t.Errorf("list once the first is done = %d", code)
	}
}

func TestNotRunning(t *testing.T) {
	dir := shortDir(t)
	code, _, errOut := run(dir, "", false, "list")
	if code != ExitNotRunning || !strings.HasPrefix(errOut, "Orrby is not running (nothing answers on "+SocketPath(dir)) {
		t.Errorf("list without Orrby = %d %q", code, errOut)
	}
	// A socket left behind by an Orrby that was killed.
	s := serve(t, "en", nil)
	_ = s.srv.ln.Close()
	if code, _, errOut := run(s.dir, "", false, "list"); code != ExitNotRunning || !strings.Contains(errOut, "not running") {
		t.Errorf("list on a stale socket = %d %q", code, errOut)
	}
	// Close removes the socket.
	s.srv.Close()
	if _, err := os.Lstat(SocketPath(s.dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("socket after Close: %v", err)
	}
}

func TestConfig(t *testing.T) {
	s := serve(t, "en", nil)
	file := filepath.Join(s.dir, "settings.json")
	if err := os.WriteFile(file, []byte(`{"url":"ldap://x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args       []string
		stdin      string
		code       int
		wantErrOut string
	}{
		{[]string{"install", "sample", "--config", file}, "", ExitFailed, "sample has no settings"},
		{[]string{"install", "sample", "--config", "-"}, `{"a":1}`, ExitFailed, "sample has no settings"},
		{[]string{"install", "tasks", "--config=" + file}, "", ExitFailed, "cannot be given by the command yet"},
		{[]string{"install", "nope", "--config", file}, "", ExitFailed, `No component "nope"`},
		{[]string{"install", "sample", "--config", "-"}, `[1]`, ExitUsage, "not a JSON object"},
		{[]string{"install", "sample", "--config", filepath.Join(s.dir, "missing")}, "", ExitUsage, "Cannot read the settings"},
		{[]string{"uninstall", "sample", "--config", file}, "", ExitUsage, "--config goes with orrby install only"},
	} {
		code, _, errOut := run(s.dir, tc.stdin, false, tc.args...)
		if code != tc.code || !strings.Contains(errOut, tc.wantErrOut) {
			t.Errorf("%v = %d %q, want %d %q", tc.args, code, errOut, tc.code, tc.wantErrOut)
		}
	}
	if s.fake.calls() != 0 {
		t.Error("a change with refused settings was applied")
	}
}

func TestUsage(t *testing.T) {
	dir := shortDir(t)
	for _, args := range [][]string{
		{"start"}, {"install"}, {"install", "a", "b"}, {"list", "sample"}, {"install", "sample", "--erase"},
		{"uninstall", "sample", "--confirm", "sample"}, {"uninstall", "sample", "--force"}, {"install", "sample", "--config"},
	} {
		if code, _, errOut := run(dir, "", false, args...); code != ExitUsage || !strings.Contains(errOut, "orrby --help") {
			t.Errorf("%v = %d %q, want a usage error", args, code, errOut)
		}
	}
	if code, out, _ := run(dir, "", false, "--help"); code != ExitOK || !strings.Contains(out, "orrby uninstall <name>") {
		t.Errorf("--help = %d %q", code, out)
	}
}

// A request the server cannot read, or of another version, is refused.
func TestProtocolRefusals(t *testing.T) {
	s := serve(t, "en", nil)
	for _, tc := range []struct{ send, code string }{
		{`{"v":2,"op":"list"}`, CodeBadVersion},
		{`not json`, CodeBadRequest},
		{`{"v":1,"op":"drop"}`, CodeBadRequest},
		{`{"v":1,"op":"install","id":"sample","erase":true}`, CodeBadRequest},
		{`{"v":1,"op":"uninstall","id":"sample","confirm":"sample"}`, CodeBadRequest},
	} {
		c, err := (&net.Dialer{}).DialContext(t.Context(), "unix", SocketPath(s.dir))
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Write([]byte(tc.send + "\n"))
		var resp Response
		if err := json.NewDecoder(c).Decode(&resp); err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
		if resp.V != Version || resp.Error == nil || resp.Error.Code != tc.code {
			t.Errorf("%s: answer %+v, want %s", tc.send, resp, tc.code)
		}
	}
	if s.fake.calls() != 0 {
		t.Error("a refused request was applied")
	}
}

func TestFailedChangeAndFrench(t *testing.T) {
	s := serve(t, "fr", nil)
	if code, out, _ := run(s.dir, "", false, "install", "sample"); code != ExitOK || out != "sample ajouté.\n" {
		t.Errorf("install in French = %d %q", code, out)
	}
	if code, out, _ := run(s.dir, "", false, "list"); code != ExitOK || !strings.Contains(out, "COMPOSANT") || !strings.Contains(out, "ajouté") {
		t.Errorf("list in French = %d %q", code, out)
	}
	s.fake.set(func(f *fakeAdmin) {
		f.fail = &api.AddonChangeFailed{Failed: "erase sample", Done: "tasks running", NotRun: "add notes",
			Backup: "/data/backups/orrby-before-addons-20261117T091500Z.db", Err: errors.New("disk")}
	})
	code, _, errOut := run(s.dir, "", false, "uninstall", "sample", "--erase", "--confirm", "sample")
	want := "La modification s'est arrêtée à « erase sample », qui a échoué (voir le journal du serveur). Fait avant : tasks running. Pas lancé : add notes. La base a d'abord été copiée dans <data>/backups/orrby-before-addons-20261117T091500Z.db.\n"
	if code != ExitFailed || errOut != want {
		t.Errorf("failed change = %d %q, want %q", code, errOut, want)
	}
	s.fake.set(func(f *fakeAdmin) { f.fail = fmt.Errorf("%w: x", api.ErrAddonBusy) })
	if code, _, errOut := run(s.dir, "", false, "install", "sample"); code != ExitFailed || !strings.Contains(errOut, "Une autre modification des composants") {
		t.Errorf("busy in French = %d %q", code, errOut)
	}
}

func TestEveryMessageInBothLanguages(t *testing.T) {
	for key := range messages["en"] {
		if _, ok := messages["fr"][key]; !ok {
			t.Errorf("%q has no French message", key)
		}
	}
	for key := range messages["fr"] {
		if _, ok := messages["en"][key]; !ok {
			t.Errorf("%q has no English message", key)
		}
	}
}

// A script runs the next command as soon as one answers: the lock of the
// first is released before its answer, so the next is never busy.
func TestBackToBackCommandsNeverBusy(t *testing.T) {
	s := serve(t, "en", nil)
	for i := range 300 {
		args := []string{"install", "sample"}
		if i%2 == 1 {
			args = []string{"uninstall", "sample"}
		}
		if code, _, errOut := run(s.dir, "", false, args...); code != ExitOK {
			t.Fatalf("command %d = %d %q", i, code, errOut)
		}
	}
}

func TestLangOf(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want string
	}{
		{map[string]string{}, "en"},
		{map[string]string{"LANG": "fr_FR.UTF-8"}, "fr"},
		{map[string]string{"LANG": "fr_FR.UTF-8", "LC_ALL": "C"}, "en"},
		{map[string]string{"LANG": "en_US.UTF-8", "LC_MESSAGES": "fr_CA"}, "fr"},
	} {
		if got := langOf(func(k string) string { return tc.env[k] }); got != tc.want {
			t.Errorf("langOf(%v) = %q, want %q", tc.env, got, tc.want)
		}
	}
}
