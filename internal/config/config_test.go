package config

import "testing"

func TestLoadDefaults(t *testing.T) {
	t.Setenv("ORRBY_PORT", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Port != 8080 {
		t.Errorf("Port = %d, want 8080", cfg.Port)
	}
}

func TestLoadPort(t *testing.T) {
	t.Setenv("ORRBY_PORT", "9000")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Port != 9000 {
		t.Errorf("Port = %d, want 9000", cfg.Port)
	}
}

func TestLoadInvalidPort(t *testing.T) {
	for _, v := range []string{"abc", "0", "-1", "65536", "80 "} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("ORRBY_PORT", v)

			if _, err := Load(); err == nil {
				t.Errorf("Load() with ORRBY_PORT=%q: want an error, got nil", v)
			}
		})
	}
}
