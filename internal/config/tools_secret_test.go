package config

import "testing"

// With the Tools container, Orrby writes its shared secret into the
// tools-secret volume of the Compose file unless told otherwise.
func TestToolsSecretFile(t *testing.T) {
	t.Setenv("ORRBY_FFMPEG", "")
	t.Setenv("ORRBY_TOOLS_LISTEN", "orrby-internal:8090")
	t.Setenv("ORRBY_TOOLS_SECRET_FILE", "")
	var cfg Config
	if err := loadTools(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.ToolsSecretFile != DefaultToolsSecretFile {
		t.Errorf("default %q", cfg.ToolsSecretFile)
	}
	t.Setenv("ORRBY_TOOLS_SECRET_FILE", "/run/orrby/../secret")
	if err := loadTools(&cfg); err != nil || cfg.ToolsSecretFile != "/run/secret" {
		t.Errorf("set: %q, %v", cfg.ToolsSecretFile, err)
	}
	t.Setenv("ORRBY_TOOLS_SECRET_FILE", "secret")
	if err := loadTools(&cfg); err == nil {
		t.Error("a relative path was accepted")
	}
}

// Without the Tools container (the binary with systemd, or Docker without
// the outils profile), no secret file is configured, even when
// ORRBY_TOOLS_SECRET_FILE is set: Orrby writes a secret only for a Tools
// service it talks to.
func TestNoToolsServiceNoSecretFile(t *testing.T) {
	t.Setenv("ORRBY_FFMPEG", "")
	t.Setenv("ORRBY_TOOLS_LISTEN", "")
	t.Setenv("ORRBY_TOOLS_URL", "")
	for _, v := range []string{"", "/tools-secret/secret", "secret"} {
		t.Setenv("ORRBY_TOOLS_SECRET_FILE", v)
		var cfg Config
		if err := loadTools(&cfg); err != nil {
			t.Errorf("ORRBY_TOOLS_SECRET_FILE=%q without ORRBY_TOOLS_LISTEN: %v", v, err)
		}
		if cfg.ToolsSecretFile != "" || cfg.ToolsListen != "" {
			t.Errorf("ORRBY_TOOLS_SECRET_FILE=%q without ORRBY_TOOLS_LISTEN: %+v", v, cfg)
		}
	}
}
