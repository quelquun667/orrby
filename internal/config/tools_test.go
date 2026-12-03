package config

import (
	"strings"
	"testing"
)

func TestParseToolsListen(t *testing.T) {
	for _, ok := range []string{"orrby-internal:8090", "10.89.0.2:8090", "[fd00::2]:8090", "127.0.0.1:8090"} {
		if err := ParseToolsListen(ok); err != nil {
			t.Errorf("ParseToolsListen(%q) = %v", ok, err)
		}
	}
	// Every interface would put the listener on the main network too.
	for _, bad := range []string{":8090", "0.0.0.0:8090", "[::]:8090", "orrby-internal", "orrby:0", "orrby:x", "orrby:70000", "a/b:8090", "user@orrby:8090"} {
		if err := ParseToolsListen(bad); err == nil {
			t.Errorf("ParseToolsListen(%q) accepted", bad)
		}
	}
}

func TestLoadTools(t *testing.T) {
	t.Setenv("ORRBY_TOOLS_LISTEN", "orrby-internal:8090")
	cfg, err := Load()
	if err != nil || cfg.ToolsListen != "orrby-internal:8090" || cfg.ToolsURL != DefaultToolsURL || cfg.FFmpeg != "" {
		t.Fatalf("Load() = %+v, %v", cfg, err)
	}
	t.Setenv("ORRBY_TOOLS_URL", "http://tools.lan:9000/")
	if cfg, err = Load(); err != nil || cfg.ToolsURL != "http://tools.lan:9000" {
		t.Fatalf("ORRBY_TOOLS_URL: %q, %v", cfg.ToolsURL, err)
	}
	for _, bad := range []string{"tools:8081", "ftp://tools", "http://u:p@tools", "http://tools/path"} {
		t.Setenv("ORRBY_TOOLS_URL", bad)
		if _, err := Load(); err == nil {
			t.Errorf("ORRBY_TOOLS_URL=%q accepted", bad)
		}
	}
	t.Setenv("ORRBY_TOOLS_URL", "")

	t.Setenv("ORRBY_FFMPEG", "/usr/bin/ffmpeg")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("both set: %v", err)
	}
	t.Setenv("ORRBY_TOOLS_LISTEN", "")
	if cfg, err = Load(); err != nil || cfg.FFmpeg != "/usr/bin/ffmpeg" || cfg.FFprobe != "/usr/bin/ffprobe" || cfg.ToolsListen != "" {
		t.Fatalf("ORRBY_FFMPEG: %+v, %v", cfg, err)
	}
	t.Setenv("ORRBY_FFPROBE", "/opt/ff/ffprobe")
	if cfg, err = Load(); err != nil || cfg.FFprobe != "/opt/ff/ffprobe" {
		t.Fatalf("ORRBY_FFPROBE: %q, %v", cfg.FFprobe, err)
	}
	t.Setenv("ORRBY_FFMPEG", "ffmpeg")
	if _, err := Load(); err == nil {
		t.Error("a relative ORRBY_FFMPEG was accepted")
	}
}
