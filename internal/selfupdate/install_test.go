package selfupdate

import (
	"runtime/debug"
	"testing"
)

// The build information of real binaries (go version -m): v0.2.0's release archive, go install
// gtix.dev/gtix@v0.2.0, and make build.
func TestMethodOf(t *testing.T) {
	info := func(version, sum string, settings ...string) *debug.BuildInfo {
		bi := &debug.BuildInfo{Main: debug.Module{Path: "gtix.dev", Version: version, Sum: sum}}
		for i := 0; i < len(settings); i += 2 {
			bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
		}
		return bi
	}
	release := info("v0.2.0", "", "-buildmode", "exe", "-trimpath", "true", "CGO_ENABLED", "0", "vcs", "git", "vcs.modified", "false")
	goInstall := info("v0.2.0", "h1:jnSgMlu4t8RowI6REXsKPDcjmHOE4j5ZZSckNWdZCtU=", "-buildmode", "exe", "CGO_ENABLED", "1")
	makeBuild := info("v0.2.1-0.20261222182916-37ae48acfaae+dirty", "", "-ldflags", `"-X main.version=v0.2.0-8-g37ae48a"`, "vcs", "git", "vcs.modified", "true")
	for _, c := range []struct {
		name    string
		info    *debug.BuildInfo
		exe     string
		want    Method
		version string // "": v0.2.0
	}{
		{"release", release, "/usr/local/bin/gtix", Release, ""},
		{"go install", goInstall, "/home/u/go/bin/gtix", GoInstall, ""},
		{"make build", makeBuild, "/src/gtix/bin/gtix", Unknown, ""},
		{"homebrew", release, "/opt/homebrew/Cellar/gtix/0.2.0/bin/gtix", Homebrew, ""},
		{"linuxbrew", release, "/home/linuxbrew/.linuxbrew/Cellar/gtix/0.2.0/bin/gtix", Homebrew, ""},
		{"no build info", nil, "/usr/local/bin/gtix", Unknown, ""},
		{"a release modified", info("v0.2.0", "", "-trimpath", "true", "vcs", "git", "vcs.modified", "true"), "/x/gtix", Unknown, ""},
		{"a build from v0.2.0 calling itself otherwise", release, "/x/gtix", Unknown, "v0.2.1"},
		{"no vcs", info("v0.2.0", "", "-trimpath", "true"), "/x/gtix", Unknown, ""},
		{"devel", info("(devel)", "", "-trimpath", "true", "vcs", "git", "vcs.modified", "false"), "/x/gtix", Unknown, ""},
	} {
		if c.version == "" {
			c.version = "v0.2.0"
		}
		if got := MethodOf(c.info, c.exe, c.version); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
