package cli

import (
	"os"
	"testing"
)

// TestMain lets the test binary stand in for gtix.dev: the terminal tests run it as the
// program, and the monitor runs its actions as os.Executable(), which in a test is this
// binary. Under `make cover`, GTIX_COVERDIR names where such a run writes what it ran (a
// binary built with -cover writes it at exit to GOCOVERDIR), so it counts in the coverage.
func TestMain(m *testing.M) {
	if os.Getenv("GTIX_TEST_MAIN") == "1" {
		if dir := os.Getenv("GTIX_COVERDIR"); dir != "" {
			os.Setenv("GOCOVERDIR", dir)
		}
		os.Exit(Main())
	}
	os.Exit(m.Run())
}
