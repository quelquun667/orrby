package quota

import (
	"mime"
	"strings"
	"testing"
)

// The built-in table knows the common extensions by itself: these types do
// not come from the machine (the Docker image has no mime.types), so a rule
// on a family refuses the same files everywhere.
func TestMimeFromNameKnowsTheCommonExtensions(t *testing.T) {
	want := map[string]string{
		"film.mov": "video/quicktime", "film.MKV": "video/x-matroska", "film.avi": "video/x-msvideo",
		"film.wmv": "video/x-ms-wmv", "a.7z": "application/x-7z-compressed", "a.rar": "application/vnd.rar",
		"a.tar": "application/x-tar", "setup.msi": "application/x-msi", "run.bat": "application/x-msdos-program",
		"run.sh": "application/x-sh",
	}
	for name, typ := range want {
		ext := strings.ToLower(name[strings.LastIndexByte(name, '.'):])
		if got := mimeTable[ext]; got != typ {
			t.Errorf("table[%s] = %q, want %q", ext, got, typ)
		}
		if got := MimeFromName(name); got != typ {
			t.Errorf("MimeFromName(%q) = %q, want %q", name, got, typ)
		}
	}
	videos := []Rule{rule(1, ScopeServer, 0, KindMime, "video/*", EffectDeny)}
	archives := []Rule{rule(2, ScopeServer, 0, KindMime, "application/x-7z-compressed", EffectDeny)}
	for _, name := range []string{"a.mov", "a.mkv", "a.avi", "a.wmv", "a.mp4", "a.webm", "a.m4v", "a.3gp"} {
		if ok, _ := FileTypeAllowed(videos, name, MimeFromName(name), Place{SpaceID: 1}); ok {
			t.Errorf("video/* lets %s through", name)
		}
	}
	if ok, _ := FileTypeAllowed(archives, "a.7z", MimeFromName("a.7z"), Place{SpaceID: 1}); ok {
		t.Error("application/x-7z-compressed lets a.7z through")
	}
	if got := MimeFromName("noext"); got != "" {
		t.Errorf("MimeFromName(noext) = %q, want none", got)
	}
}

// RegisterMimeTypes gives the table to Go's: the explorer and the previews
// see the same types as the rules.
func TestRegisterMimeTypes(t *testing.T) {
	if err := RegisterMimeTypes(); err != nil {
		t.Fatal(err)
	}
	for ext, typ := range map[string]string{".mkv": "video/x-matroska", ".7z": "application/x-7z-compressed", ".md": "text/markdown"} {
		got, _, _ := strings.Cut(mime.TypeByExtension(ext), ";")
		if got != typ {
			t.Errorf("mime.TypeByExtension(%s) = %q, want %q", ext, got, typ)
		}
	}
}

// A trailing dot or space, a format character (zero width joiners) or the
// case never hide an extension from a rule.
func TestFileTypeAllowedReadsTheNormalName(t *testing.T) {
	exe := []Rule{rule(1, ScopeServer, 0, KindExtension, "exe", EffectDeny)}
	videos := []Rule{rule(2, ScopeServer, 0, KindMime, "video/*", EffectDeny)}
	for _, name := range []string{
		"tool.exe", "tool.EXE", "tool.exe.", "tool.exe..", "tool.exe ", "tool.exe . ",
		"tool.exe\u200d", "tool.exe\u200c", "tool.ex\u200de", "tool.exe\u200b", "tool.exe\u2060.",
	} {
		if ok, _ := FileTypeAllowed(exe, name, MimeFromName(name), Place{SpaceID: 1}); ok {
			t.Errorf("exe lets %q through", name)
		}
	}
	for _, name := range []string{"film.mov.", "film.MKV ", "film.avi\u200d"} {
		if ok, _ := FileTypeAllowed(videos, name, MimeFromName(name), Place{SpaceID: 1}); ok {
			t.Errorf("video/* lets %q through", name)
		}
	}
	for _, name := range []string{"tool.exe.txt", "tool", "readme-exe.", "exe"} {
		if ok, _ := FileTypeAllowed(exe, name, MimeFromName(name), Place{SpaceID: 1}); !ok {
			t.Errorf("exe refuses %q", name)
		}
	}
	if got := NormalName("Tool.Exe\u200d. "); got != "tool.exe" {
		t.Errorf("NormalName = %q, want tool.exe", got)
	}
}
