package config

import "testing"

func TestLoadHeavyJobs(t *testing.T) {
	t.Setenv("ORRBY_HEAVY_JOBS", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HeavyJobs != 1 {
		t.Errorf("HeavyJobs = %d by default, want 1", cfg.HeavyJobs)
	}
	t.Setenv("ORRBY_HEAVY_JOBS", "4")
	if cfg, err = Load(); err != nil || cfg.HeavyJobs != 4 {
		t.Errorf("ORRBY_HEAVY_JOBS=4: HeavyJobs = %d, error %v", cfg.HeavyJobs, err)
	}
	for _, v := range []string{"0", "-1", "65", "two", " 2"} {
		t.Setenv("ORRBY_HEAVY_JOBS", v)
		if _, err := Load(); err == nil {
			t.Errorf("ORRBY_HEAVY_JOBS=%q: want an error, got nil", v)
		}
	}
}
