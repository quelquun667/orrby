package addon_test

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/quelquun667/orrby"

// allowedCore says whether an addon package may depend on the in-module
// package dep: only internal/addon (the contract), internal/access (pure
// access rules), internal/addonshare and internal/addonaccess (pure rules of
// a share and of who may use a component, 1.9.0: addon.ShareView carries
// addonshare.Entry) and the addon packages themselves. Everything else of the
// core, listed anywhere or not, is reached through addon.Host. It is an allow
// list so that a new core package is closed to addons without anyone
// remembering to add it to a list of forbidden ones.
func allowedCore(dep string) bool {
	switch {
	case !strings.HasPrefix(dep, module+"/"):
		return true // standard library and third-party modules
	case dep == module+"/internal/addon" || dep == module+"/internal/access",
		dep == module+"/internal/addonshare" || dep == module+"/internal/addonaccess":
		return true
	}
	return strings.HasPrefix(dep, module+"/internal/addon/") || strings.HasPrefix(dep, module+"/internal/addons/")
}

// buildConfig is one way the binary is compiled. The published binaries are
// built with CGO_ENABLED=0 for linux/amd64 and linux/arm64 (Dockerfile,
// .goreleaser.yaml), the tests with cgo on the host. A file with a build
// constraint only shows in some of them, so the guard looks at each.
type buildConfig struct {
	name string
	env  []string
}

var buildConfigs = []buildConfig{
	{"host", nil},
	{"linux/amd64 nocgo", []string{"GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0"}},
	{"linux/arm64 nocgo", []string{"GOOS=linux", "GOARCH=arm64", "CGO_ENABLED=0"}},
}

// config returns the build configurations with the given names.
func config(names ...string) []buildConfig {
	var out []buildConfig
	for _, c := range buildConfigs {
		if slices.Contains(names, c.name) {
			out = append(out, c)
		}
	}
	return out
}

// guardedTags are the build tags the guard looks at: "addontest" registers
// the sample addon, which is not in a release.
var guardedTags = []string{"", "addontest"}

// goList runs go list at the module root and returns its output lines.
func goList(t *testing.T, env []string, args ...string) []string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "go", append([]string{"list", "-e"}, args...)...) //nolint:gosec // fixed go list arguments from this file
	cmd.Dir = "../.."
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	if err != nil {
		var stderr string
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			stderr = string(ee.Stderr)
		}
		t.Fatalf("go list %v: %v\n%s", args, err, stderr)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// forbiddenDeps returns, for each package matched by patterns, the core
// packages among its transitive dependencies that addons may not use, in
// each of the build configurations. listed holds the packages go list
// matched in any of them.
func forbiddenDeps(t *testing.T, configs []buildConfig, tags string, patterns ...string) (listed []string, bad map[string][]string) {
	t.Helper()
	args := []string{"-tags", tags, "-f", "{{.ImportPath}}{{range .Deps}} {{.}}{{end}}"}
	bad = map[string][]string{}
	for _, cfg := range configs {
		for _, line := range goList(t, cfg.env, append(args, patterns...)...) {
			fields := strings.Fields(line)
			if len(fields) == 0 {
				continue
			}
			listed = append(listed, fields[0])
			for _, dep := range fields[1:] {
				if !allowedCore(dep) && !slices.Contains(bad[fields[0]], dep) {
					bad[fields[0]] = append(bad[fields[0]], dep)
				}
			}
		}
	}
	return listed, bad
}

func TestAddonsDoNotImportTheCore(t *testing.T) {
	var seen []string
	for _, tags := range guardedTags {
		listed, bad := forbiddenDeps(t, buildConfigs, tags, "./internal/addon/...", "./internal/addons/...")
		if !slices.Contains(listed, module+"/internal/addons/all") || !slices.Contains(listed, module+"/internal/addon") {
			t.Fatalf("tags %q: go list did not match the addon packages: %v", tags, listed)
		}
		seen = append(seen, listed...)
		for pkg, deps := range bad {
			t.Errorf("tags %q: %s depends on %v; addons reach the core through addon.Host only", tags, pkg, deps)
		}
	}
	if sample := module + "/internal/addon/addontest/sample"; !slices.Contains(seen, sample) {
		t.Errorf("the guard never looked at the sample addon (%s): the addontest tag is not covered", sample)
	}
}

// TestImportGuardAllowsAddons wants the guard to let through what an addon
// may use: the contract, the access rules, the test host and another addon
// package.
func TestImportGuardAllowsAddons(t *testing.T) {
	pkg := module + "/internal/addon/testdata/goodaddon"
	listed, bad := forbiddenDeps(t, buildConfigs, "", "./internal/addon/testdata/goodaddon")
	if !slices.Contains(listed, pkg) {
		t.Fatalf("go list did not match the fixture: %v", listed)
	}
	if len(bad) != 0 {
		t.Errorf("the guard refuses what an addon may import: %v", bad)
	}
	all := goList(t, nil, "-deps", "-f", "{{.ImportPath}}", "./internal/addon/testdata/goodaddon")
	for _, want := range []string{"internal/addon", "internal/access", "internal/addon/addontest", "internal/addons/all"} {
		if !slices.Contains(all, module+"/"+want) {
			t.Errorf("the fixture does not import %s, so it proves nothing", want)
		}
	}
}

// TestImportGuardCatchesTheCore runs the guard on fixture packages that each
// break it in one way and wants the named dependency to be found. A fixture
// with a build constraint is only seen in the configurations that build it.
func TestImportGuardCatchesTheCore(t *testing.T) {
	for _, c := range []struct {
		fixture, tags, want string
		configs             []buildConfig
	}{
		{"badaddon", "", "internal/db/store", buildConfigs},
		{"badstorage", "", "internal/storage", buildConfigs},
		{"baddb", "", "internal/db", buildConfigs},
		{"badindirect", "", "internal/auth", buildConfigs},
		{"badtagged", "addontest", "internal/secrets", buildConfigs},
		{"badnocgo", "", "internal/db/store", config("linux/amd64 nocgo")},
		{"badarm64", "", "internal/storage", config("linux/arm64 nocgo")},
	} {
		pkg := module + "/internal/addon/testdata/" + c.fixture
		listed, bad := forbiddenDeps(t, c.configs, c.tags, "./internal/addon/testdata/"+c.fixture)
		if !slices.Contains(listed, pkg) {
			t.Errorf("%s: go list did not match the fixture: %v", c.fixture, listed)
		}
		if !slices.Contains(bad[pkg], module+"/"+c.want) {
			t.Errorf("%s: guard missed the import of %s: %v", c.fixture, c.want, bad)
		}
	}
}

// TestImportGuardSeesEachBuildConfiguration pins what the fixtures above rely
// on: the host configuration does not see a file built only without cgo or
// only for arm64, so a guard that looked at the host alone would pass.
func TestImportGuardSeesEachBuildConfiguration(t *testing.T) {
	for _, fixture := range []string{"badnocgo", "badarm64"} {
		_, bad := forbiddenDeps(t, config("host"), "", "./internal/addon/testdata/"+fixture)
		if len(bad) != 0 {
			t.Errorf("%s: the host configuration already sees %v; the fixture proves nothing", fixture, bad)
		}
	}
}

func TestSampleAddonOnlyWithTag(t *testing.T) {
	sample := module + "/internal/addon/addontest/sample"
	plain := goList(t, nil, "-deps", "-f", "{{.ImportPath}}", "./cmd/orrby", "./internal/addons/all")
	if slices.Contains(plain, sample) {
		t.Fatalf("the default build contains the sample addon")
	}
	if !slices.Contains(plain, module+"/internal/addon") {
		t.Fatalf("go list -deps of the default build misses internal/addon: %v", plain)
	}
	tagged := goList(t, nil, "-tags", "addontest", "-deps", "-f", "{{.ImportPath}}", "./internal/addons/all")
	if !slices.Contains(tagged, sample) {
		t.Fatalf("-tags addontest does not register the sample addon")
	}
}
