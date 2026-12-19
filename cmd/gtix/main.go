// Command gtix is a git-distributed ticket tracker with a live terminal monitor.
package main

import (
	"os"

	"github.com/rrusinov/gtix/internal/cli"
)

var version = "dev"

func main() {
	cli.Version = version
	os.Exit(cli.Main())
}
