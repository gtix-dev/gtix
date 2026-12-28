package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// commit records every pending change of the store, if any. Ticket files are added with
// -f: an ignore rule of the user (core.excludesFile) or on the branch must not keep them, or
// their logs, out of the history without a word.
func (s *Store) commit(msg string) error {
	if err := s.stage(); err != nil {
		return err
	}
	pending := s.Pending()
	if _, err := git(s.Root, "diff", "--cached", "--quiet"); err == nil {
		_ = os.Remove(s.pendingPath()) // nothing staged: whatever was pending is committed
		return nil
	}
	switch {
	case len(pending) == 1 && msg == "gtix: pending changes":
		msg = pending[0]
	case len(pending) > 0: // one commit for the batch, every change named in it
		lines := pending
		if msg != "gtix: pending changes" {
			lines = append(lines, msg)
		}
		msg = fmt.Sprintf("gtix: %d changes\n\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if _, err := git(s.Root, "commit", "-q", "-m", msg); err != nil {
		e := &UncommittedError{Err: err}
		e.Hint = signingHintFor(s.Root, err)
		return e
	}
	_ = os.Remove(s.pendingPath())
	return nil
}

// stage adds every change of the store to the index, the ticket files with -f (see commit).
func (s *Store) stage() error {
	if _, err := git(s.Root, "add", "-A", "--", "."); err != nil {
		return err
	}
	var specs []string // only patterns that match: git refuses a pathspec that matches nothing
	for _, ext := range []string{"md", "jsonl"} {
		if found, _ := filepath.Glob(filepath.Join(s.Root, "tickets", "*."+ext)); len(found) > 0 {
			specs = append(specs, ":(glob)tickets/*."+ext)
		}
	}
	if len(specs) > 0 {
		if _, err := git(s.Root, append([]string{"add", "-A", "-f", "--"}, specs...)...); err != nil {
			return err
		}
	}
	return nil
}

// UncommittedError is a commit of the store that failed after the change was written: the
// tickets show the change, and the next change or sync commits it. Its message says so, with
// what git needed when that can be told from the configuration (a signing key to unlock).
type UncommittedError struct {
	Err  error
	Hint string
}

// Saved is how the message of an UncommittedError starts; the monitor looks for it in the
// output of the commands it runs.
const Saved = "saved, not committed yet"

func (e *UncommittedError) Error() string {
	msg := Saved + " (the next change or `gtix sync` commits it): " + e.Err.Error()
	if e.Hint != "" {
		msg += "\n" + e.Hint
	}
	return msg
}

func (e *UncommittedError) Unwrap() error { return e.Err }

// NeedsYou reports whether err is git stopping for something only the user can give: a
// signing key to unlock, a passphrase, a password or a host key to confirm for origin.
func NeedsYou(err error) bool {
	var unc *UncommittedError
	if errors.As(err, &unc) {
		return unc.Hint != ""
	}
	low := strings.ToLower(err.Error())
	for _, s := range []string{"permission denied", "passphrase", "authentication failed", "could not read username",
		"could not read password", "host key verification failed", "terminal prompts disabled", "load key"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// signingHintFor is signingHint when a commit failed with err for its signature, else "".
func signingHintFor(dir string, err error) string {
	low := strings.ToLower(err.Error())
	for _, s := range []string{"sign", "passphrase", "load key", "failed to write commit object"} {
		if strings.Contains(low, s) {
			return signingHint(dir)
		}
	}
	return ""
}

// signingHint says how to unlock the key git signs commits with, when it signs them.
func signingHint(dir string) string {
	if on, _ := git(dir, "config", "--bool", "commit.gpgsign"); strings.TrimSpace(on) != "true" {
		return ""
	}
	format, _ := git(dir, "config", "gpg.format")
	key, _ := git(dir, "config", "user.signingkey")
	key = strings.TrimSpace(key)
	switch strings.TrimSpace(format) {
	case "ssh":
		if k, ok := strings.CutSuffix(key, ".pub"); ok {
			return "git signs commits with " + k + ": load it into your ssh-agent (ssh-add " + k + "), then run `gtix sync`"
		}
		return "git signs commits with an SSH key: load it into your ssh-agent (ssh-add), then run `gtix sync`"
	case "x509":
		return "git signs commits with an X.509 certificate: unlock it, then run `gtix sync`"
	}
	return "git signs commits with GPG: unlock the key in gpg-agent (for example by signing anything in a terminal), then run `gtix sync`"
}
