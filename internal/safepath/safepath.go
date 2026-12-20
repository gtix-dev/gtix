// Package safepath keeps gtix's writes into a repository inside it: a file of a repository
// somebody else wrote may be a symbolic link to anywhere.
package safepath

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Confined refuses a path in the repository top that leads outside it, through a symbolic
// link of the file or of a directory above it: in a repository somebody else wrote,
// .vibe/config.toml may well point at ~/.bashrc. A link that stays inside is fine
// (CLAUDE.md -> AGENTS.md). Paths outside top are not its business.
func Confined(top, p string) error {
	if top == "" {
		return nil
	}
	rel, err := filepath.Rel(top, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	realTop, err := filepath.EvalSymlinks(top)
	if err != nil {
		return err
	}
	at := p // the deepest part of the path that exists decides where it leads
	for {
		if _, err := os.Lstat(at); err == nil {
			break
		}
		if at == top || filepath.Dir(at) == at {
			return nil
		}
		at = filepath.Dir(at)
	}
	real, err := filepath.EvalSymlinks(at)
	if err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	r, err := filepath.Rel(realTop, real)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s leads outside the repository (to %s), so gtix leaves it alone", p, real)
	}
	if r == ".git" || strings.HasPrefix(r, ".git"+string(filepath.Separator)) { // git's own files: config, hooks
		return fmt.Errorf("%s leads into the repository's .git (to %s), so gtix leaves it alone", p, real)
	}
	return nil
}
