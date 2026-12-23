package store

import (
	"os"
	"syscall"
)

// ownedByMe tells whether the current user owns path: a store found by looking upward must
// be one's own, or a directory such as /tmp would hand everyone's commands to whoever made a
// .gtix-tickets there (git refuses the same, safe.directory).
var ownedByMe = func(path string) bool { // a variable: tests cannot make another user's directory
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
