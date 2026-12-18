package api

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/quelquun667/orrby/internal/filecrypt"
)

// filesCryptGoTypes are the Go types of the JSON of the encryption of the
// files, by their TypeScript name: each one's JSON fields must be the
// line of testdata/files-crypt-fields.txt. The server's types
// (files_crypt_json.go) are added here as they are written.
var filesCryptGoTypes = map[string]any{
	"FilesEncryption":      filesEncryptionJSON{},
	"FilesEncryptionCheck": filesEncryptionCheckJSON{},
	"RecoveryKeyFile":      RecoveryKeyFile{},
	"FilesEncryptionStart": filesEncryptionStartRequest{},
	"FilesCryptProblem":    filesCryptProblemJSON{},
}

// readFields reads testdata/files-crypt-fields.txt: the interfaces and
// the unions, each with its fields or values in order.
func readFields(t *testing.T) (ifaces, unions map[string][]string) {
	t.Helper()
	b, err := os.ReadFile("testdata/files-crypt-fields.txt")
	if err != nil {
		t.Fatal(err)
	}
	ifaces, unions = map[string][]string{}, map[string][]string{}
	for line := range strings.SplitSeq(string(b), "\n") {
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || f[0] == "#":
		case f[0] == "=":
			unions[f[1]] = f[2:]
		default:
			ifaces[f[0]] = f[1:]
		}
	}
	return ifaces, unions
}

var (
	tsComment = regexp.MustCompile(`(?s)/\*.*?\*/|//[^\n]*`)
	tsField   = regexp.MustCompile(`(\w+)(\??)\s*:`)
	tsString  = regexp.MustCompile(`'([^']*)'`)
)

// tsBlock is the text of "export interface name {...}" or "export type
// name = ...;" in types.ts, comments removed.
func tsBlock(t *testing.T, src, start, end string) string {
	t.Helper()
	i := strings.Index(src, start)
	if i < 0 {
		t.Fatalf("types.ts has no %q", start)
	}
	j := strings.Index(src[i:], end)
	if j < 0 {
		t.Fatalf("types.ts: %q never ends", start)
	}
	return tsComment.ReplaceAllString(src[i+len(start):i+j], "")
}

// goJSONFields are the JSON names of a struct's fields, "?" when omitempty.
func goJSONFields(v any) []string {
	var out []string
	rt := reflect.TypeOf(v)
	for i := range rt.NumField() {
		tag := rt.Field(i).Tag.Get("json")
		name, opts, _ := strings.Cut(tag, ",")
		if name == "-" || name == "" {
			continue
		}
		if strings.Contains(opts, "omitempty") || strings.Contains(opts, "omitzero") {
			name += "?"
		}
		out = append(out, name)
	}
	return out
}

// The JSON of the encryption of the files: the fields written down in
// testdata, the TypeScript of types.ts, the Go types of the server, and the
// words of internal/filecrypt all say the same.
func TestFilesCryptJSONMatchesWeb(t *testing.T) {
	src, err := os.ReadFile("../../web/src/lib/api/types.ts")
	if err != nil {
		t.Fatal(err)
	}
	ifaces, unions := readFields(t)
	if len(ifaces) != 5 || len(unions) != 7 {
		t.Fatalf("%d interfaces and %d unions in testdata, want 5 and 7", len(ifaces), len(unions))
	}
	for name, want := range ifaces {
		body := tsBlock(t, string(src), "export interface "+name+" {", "\n}")
		var got []string
		for _, m := range tsField.FindAllStringSubmatch(body, -1) {
			got = append(got, m[1]+m[2])
		}
		if !slices.Equal(got, want) {
			t.Errorf("interface %s in types.ts: %v, want %v", name, got, want)
		}
		if v, ok := filesCryptGoTypes[name]; ok && !slices.Equal(goJSONFields(v), want) {
			t.Errorf("Go type of %s: %v, want %v", name, goJSONFields(v), want)
		}
	}
	for name, want := range unions {
		body := tsBlock(t, string(src), "export type "+name+" =", ";")
		var got []string
		for _, m := range tsString.FindAllStringSubmatch(body, -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, want) {
			t.Errorf("type %s in types.ts: %v, want %v", name, got, want)
		}
	}
	// The words of internal/filecrypt are the web's.
	strs := func(vs ...any) []string {
		var out []string
		for _, v := range vs {
			out = append(out, reflect.ValueOf(v).String())
		}
		return out
	}
	for name, goWords := range map[string][]string{
		"FilesCryptState": strs(filecrypt.StateOff, filecrypt.StateEncrypting, filecrypt.StateOn, filecrypt.StateDecrypting),
		"FilesCryptPauseReason": strs(filecrypt.PauseAdmin, filecrypt.PauseServiceDown, filecrypt.PauseKeyLocked,
			filecrypt.PauseProblems),
		"BucketVersioning": strs(filecrypt.VersioningEnabled, filecrypt.VersioningSuspended, filecrypt.VersioningOff,
			filecrypt.VersioningUnknown),
		"BucketSetting": strs(filecrypt.SettingOn, filecrypt.SettingOff, filecrypt.SettingUnknown),
		"FilesCryptWarning": strs(filecrypt.WarnVersionsKept, filecrypt.WarnVersionsHistory, filecrypt.WarnVersionsUnknown,
			filecrypt.WarnObjectLock, filecrypt.WarnReplication, filecrypt.WarnOldStoragePlain, filecrypt.WarnOffsiteUnprotected),
		"FilesCryptProblemKind": strs(filecrypt.ProblemMissing, filecrypt.ProblemDamaged, filecrypt.ProblemUnknownKey,
			filecrypt.ProblemMismatch, filecrypt.ProblemReadFailed, filecrypt.ProblemForeignHeader),
	} {
		if !slices.Equal(goWords, unions[name]) {
			t.Errorf("%s: filecrypt says %v, testdata %v", name, goWords, unions[name])
		}
	}
	// The reflection reads a struct the way the server's types will be read.
	type sample struct {
		KeyID    string `json:"keyId"`
		FileName string `json:"fileName"`
		Text     string `json:"text"`
		Skipped  string `json:"-"`
		Rate     *int64 `json:"rate,omitempty"`
	}
	if got := goJSONFields(sample{}); !slices.Equal(got, []string{"keyId", "fileName", "text", "rate?"}) {
		t.Errorf("goJSONFields = %v", got)
	}
}
