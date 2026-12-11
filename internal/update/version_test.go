package update

import (
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	good := map[string]Version{
		"1.2.3":            {1, 2, 3},
		"v1.2.3":           {1, 2, 3},
		"0.0.0":            {0, 0, 0},
		"10.20.30":         {10, 20, 30},
		"v999999999.0.1":   {999999999, 0, 1},
		"v1.10.0":          {1, 10, 0},
		"1.1.0":            {1, 1, 0},
		"v0.7.0":           {0, 7, 0},
		"v123456789.1.200": {123456789, 1, 200},
	}
	for in, want := range good {
		got, ok := Parse(in)
		if !ok || got != want {
			t.Errorf("Parse(%q) = %v, %v; want %v, true", in, got, ok, want)
		}
	}
	for _, in := range []string{
		"", "dev", "dry-run", "9e8dbb0", "1.1", "1.1.0.1", "1.1.0-dirty", "v1.1.0-3-g9e8dbb0",
		"1.1.0-rc.1", "01.1.0", "1.01.0", "1.1.00", "1..0", " 1.1.0", "1.1.0\n", "vv1.1.0",
		"V1.1.0", "1.1.x", "+1.1.0", "-1.1.0", "1234567890.0.0", "１.1.0",
	} {
		if v, ok := Parse(in); ok {
			t.Errorf("Parse(%q) = %v, true; want false", in, v)
		}
	}
}

func TestParseTag(t *testing.T) {
	if v, ok := ParseTag("v1.2.0"); !ok || v != (Version{1, 2, 0}) {
		t.Errorf("ParseTag(v1.2.0) = %v, %v", v, ok)
	}
	for _, in := range []string{"1.2.0", "", "latest", "v1.2", "v1.2.0-beta"} {
		if _, ok := ParseTag(in); ok {
			t.Errorf("ParseTag(%q) is valid; want refused (a tag is vX.Y.Z)", in)
		}
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.10.0", "1.9.0", 1},
		{"1.9.0", "1.10.0", -1},
		{"2.0.0", "1.99.99", 1},
		{"1.1.10", "1.1.9", 1},
		{"1.1.0", "1.1.0", 0},
		{"0.7.0", "1.0.0", -1},
		{"1.0.1", "1.0.0", 1},
	}
	for _, c := range cases {
		a, _ := Parse(c.a)
		b, _ := Parse(c.b)
		if got := a.Compare(b); got != c.want {
			t.Errorf("%s vs %s = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestStatus(t *testing.T) {
	cases := []struct {
		enabled         bool
		running, latest string
		want            string
	}{
		{true, "1.1.0", "1.2.0", StateAvailable},
		{true, "v1.1.0", "1.2.0", StateAvailable},
		{true, "1.9.0", "1.10.0", StateAvailable},
		{true, "1.2.0", "1.2.0", StateUpToDate},
		{true, "1.3.0", "1.2.0", StateUpToDate},
		{true, "1.10.0", "1.9.0", StateUpToDate},
		{true, "dev", "1.2.0", StateUnreleased},
		{true, "9e8dbb0", "1.2.0", StateUnreleased},
		{true, "v1.1.0-3-g9e8dbb0", "1.2.0", StateUnreleased},
		{true, "1.1.0", "", StatePending},
		{true, "dev", "", StatePending},
		{false, "1.1.0", "1.2.0", StateOff},
		{false, "1.1.0", "", StateOff},
	}
	for _, c := range cases {
		if got := Status(c.enabled, c.running, c.latest); got != c.want {
			t.Errorf("Status(%v, %q, %q) = %q, want %q", c.enabled, c.running, c.latest, got, c.want)
		}
		if got, want := Available(c.enabled, c.running, c.latest), c.want == StateAvailable; got != want {
			t.Errorf("Available(%v, %q, %q) = %v, want %v", c.enabled, c.running, c.latest, got, want)
		}
	}
}

func TestReleaseURL(t *testing.T) {
	if got, want := ReleaseURL("1.2.0"), "https://github.com/quelquun667/orrby/releases/tag/v1.2.0"; got != want {
		t.Errorf("ReleaseURL = %q, want %q", got, want)
	}
	for _, in := range []string{"", "dev", "1.2.0/../../evil", "https://evil.example/v1.2.0"} {
		if got := ReleaseURL(in); got != "" {
			t.Errorf("ReleaseURL(%q) = %q, want empty", in, got)
		}
	}
}

func TestNextAttempt(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	ok := State{Latest: "1.1.0", AttemptAt: now.Add(-time.Hour), CheckedAt: now.Add(-time.Hour)}
	failed := State{Latest: "1.1.0", AttemptAt: now.Add(-time.Hour), CheckedAt: now.Add(-48 * time.Hour), Error: ErrStatus}
	cases := []struct {
		name           string
		st             State
		start, recheck bool
		want           time.Time
	}{
		{"never asked, at start", State{}, true, false, now.Add(FirstDelay)},
		{"never asked, later", State{}, false, false, now.Add(FirstDelay)},
		{"restart after a success keeps the day", ok, true, false, now.Add(23 * time.Hour)},
		{"restart after a failure keeps the 6 h", failed, true, false, now.Add(5 * time.Hour)},
		{"restart long after: a minute after the start", State{AttemptAt: now.Add(-72 * time.Hour)}, true, false, now.Add(FirstDelay)},
		{"after a success", ok, false, false, now.Add(23 * time.Hour)},
		{"after a failure", failed, false, false, now.Add(5 * time.Hour)},
		{"turned back on: at once", ok, false, true, now},
		{"turned back on just after a request", State{AttemptAt: now.Add(-5 * time.Second)}, false, true, now.Add(10 * time.Second)},
		{"turned back on, never asked", State{}, true, true, now},
		// The clock was ahead, then set right: the kept date is a year away.
		{"restart, a request dated a year later", State{Latest: "1.1.0", AttemptAt: now.AddDate(1, 0, 0)}, true, false, now.Add(Interval)},
		{"restart, a failed request dated a year later", State{AttemptAt: now.AddDate(1, 0, 0), Error: ErrStatus}, true, false, now.Add(RetryDelay)},
		{"later, a request dated a year later", State{AttemptAt: now.AddDate(1, 0, 0)}, false, false, now.Add(Interval)},
		{"turned back on, a request dated a year later", State{AttemptAt: now.AddDate(1, 0, 0)}, false, true, now.Add(RecheckGap)},
	}
	for _, c := range cases {
		if got := NextAttempt(c.st, now, c.start, c.recheck); !got.Equal(c.want) {
			t.Errorf("%s: NextAttempt = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestDisplay(t *testing.T) {
	for in, want := range map[string]string{
		"1.1.0": "1.1.0", "v1.1.0": "1.1.0", "dev": "dev", "9e8dbb0": "9e8dbb0", "v1.1.0-3-g9e8dbb0": "v1.1.0-3-g9e8dbb0",
	} {
		if got := Display(in); got != want {
			t.Errorf("Display(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInstallKind(t *testing.T) {
	if InstallKind("docker") != InstallDocker {
		t.Error("ORRBY_INSTALL=docker is not docker")
	}
	if InstallKind("podman") != InstallPodman {
		t.Error("ORRBY_INSTALL=podman is not podman")
	}
	for _, in := range []string{"", "Docker", "binary", "Podman", "k8s"} {
		if InstallKind(in) != InstallBinary {
			t.Errorf("ORRBY_INSTALL=%q is not binary", in)
		}
	}
}

func TestDetectInstall(t *testing.T) {
	cases := []struct {
		name, env, container string
		file                 bool
		want                 string
	}{
		{"image on Docker", "docker", "", false, InstallDocker},
		{"image, container=podman", "docker", "podman", false, InstallPodman},
		{"image, /run/.containerenv", "docker", "", true, InstallPodman},
		{"image, both signs", "docker", "podman", true, InstallPodman},
		{"image, another container variable", "docker", "oci", false, InstallDocker},
		{"binary on a Podman host", "", "podman", true, InstallBinary},
		{"binary", "", "", false, InstallBinary},
		{"unknown kind with a sign", "k8s", "podman", true, InstallBinary},
		{"podman set by hand", "podman", "", false, InstallPodman},
	}
	for _, c := range cases {
		if got := DetectInstall(c.env, c.container, c.file); got != c.want {
			t.Errorf("%s: DetectInstall(%q, %q, %v) = %q, want %q", c.name, c.env, c.container, c.file, got, c.want)
		}
	}
}

// DetectInstallFrom reads ORRBY_INSTALL, container and /run/.containerenv
// from the host, and nothing else.
func TestDetectInstallFrom(t *testing.T) {
	cases := []struct {
		name string
		vars map[string]string
		file bool
		want string
	}{
		{"image on Docker", map[string]string{"ORRBY_INSTALL": "docker"}, false, InstallDocker},
		{"image, container=podman", map[string]string{"ORRBY_INSTALL": "docker", "container": "podman"}, false, InstallPodman},
		{"image, /run/.containerenv", map[string]string{"ORRBY_INSTALL": "docker"}, true, InstallPodman},
		{"podman set by hand", map[string]string{"ORRBY_INSTALL": "podman"}, false, InstallPodman},
		{"binary with the signs", map[string]string{"container": "podman"}, true, InstallBinary},
		{"nothing", nil, false, InstallBinary},
	}
	for _, c := range cases {
		var asked []string
		got := DetectInstallFrom(
			func(k string) string { return c.vars[k] },
			func(p string) bool { asked = append(asked, p); return c.file && p == "/run/.containerenv" },
		)
		if got != c.want {
			t.Errorf("%s: DetectInstallFrom = %q, want %q", c.name, got, c.want)
		}
		if len(asked) != 1 || asked[0] != "/run/.containerenv" {
			t.Errorf("%s: files looked at = %v, want /run/.containerenv", c.name, asked)
		}
	}
}
