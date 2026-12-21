// Package coderepo reads and binds what gtix needs of the code repository around the working
// directory: who acts, the branch, its scope, and the commits since a ticket was started.
// It runs git there with Env, and never touches the ticket store.
package coderepo

import (
	"os"
	"os/exec"
	"slices"
	"strings"
)

// repoLocalEnv are the variables git sets for hooks and aliases (from git rev-parse
// --local-env-vars) that pin a command to one repository, index or work tree. Run from a hook
// of the code repository, they would point the store's git at the code branch and its index.
// Config given with "git -c" (GIT_CONFIG_PARAMETERS, GIT_CONFIG_COUNT) passes through, as
// git passes it to submodules: sandboxes set credentials and safe.directory that way.
var repoLocalEnv = []string{"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_OBJECT_DIRECTORY",
	"GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE", "GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR", "GIT_NAMESPACE"}

// Env is the environment without repoLocalEnv, for every git that gtix runs: the store's
// own commands, and those that find the code repository from the working directory.
func Env() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.Contains(repoLocalEnv, k)
	})
}

// Git runs git in the working directory (the code repository) with Env.
func Git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Env = append(Env(), "LC_ALL=C") // its messages are read too ("not a git repository", "git version")
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// Root is the top directory of the code repository around the working directory.
func Root() (string, error) { return Git("rev-parse", "--show-toplevel") }

// Actor names who acts: $GTIX_ACTOR, else git user.name, else $USER.
func Actor() string {
	if a := os.Getenv("GTIX_ACTOR"); a != "" {
		return a
	}
	if n, err := Git("config", "user.name"); err == nil && n != "" {
		return n
	}
	if u := os.Getenv("USER"); u != "" {
		return u
	}
	return "unknown"
}

// Branch is the branch checked out in the working directory, "" outside git.
func Branch() string {
	out, err := Git("symbolic-ref", "-q", "--short", "HEAD")
	if err != nil {
		return "" // outside git, or a detached HEAD: no branch to record
	}
	return out
}
