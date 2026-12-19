// Command gtix is a git-distributed ticket tracker with a live terminal monitor.
package main

import (
	"os"
	"runtime/debug"

	"gtix.dev/gtix/internal/cli"
)

// version is set by the Makefile (-ldflags "-X main.version=..."); "go install ...@v1.2.3"
// leaves it empty and the module version is read from the build info instead.
var version = ""

func main() {
	cli.Version = version
	if cli.Version == "" {
		cli.Version = "dev"
		if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			cli.Version = bi.Main.Version
		}
	}
	os.Exit(cli.Main())
}
