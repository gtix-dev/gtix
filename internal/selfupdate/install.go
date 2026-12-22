package selfupdate

import (
	"runtime/debug"
	"strings"
)

// Method is how the running gtix was installed, which says how to upgrade it.
type Method int

const (
	Unknown   Method = iota // a build of another kind: only advice
	Release                 // an archive from a GitHub release: replaced in place
	GoInstall               // go install gtix.dev/gtix@version: go install again
	Homebrew                // a Homebrew formula: brew upgrade
)

// MethodOf tells how the binary at exe (symlinks resolved), built as info says and calling
// itself version, was installed. A release is the build release/sign.sh reproduces: trimmed
// paths, from an unmodified git checkout of the release's tag, so the module version Go records
// is the version gtix says it is (the link flags that set it are not recorded with trimmed
// paths); go install records the module's checksum.
func MethodOf(info *debug.BuildInfo, exe, version string) Method {
	if info == nil {
		return Unknown
	}
	if strings.Contains(exe, "/Cellar/") || strings.Contains(exe, "/homebrew/") || strings.Contains(exe, "/linuxbrew/") {
		return Homebrew
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	switch {
	case !Valid(info.Main.Version) || info.Main.Version != version || settings["vcs.modified"] == "true":
		return Unknown
	case info.Main.Sum != "":
		return GoInstall
	case settings["-trimpath"] == "true" && settings["vcs"] == "git" && settings["vcs.modified"] == "false":
		return Release
	}
	return Unknown
}
