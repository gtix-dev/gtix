// Package selfupdate tells people when a newer gtix is released and installs it on request:
// a daily look at the Go module proxy, cached, and an update that checks the release's
// signature against the maintainer's key built into gtix (see docs/development.md).
package selfupdate

import (
	"regexp"
	"strconv"
	"strings"
)

// release is a version gtix updates from or to: vMAJOR.MINOR.PATCH, no pre-release, no build
// metadata. Anything else (a development build, a pseudo-version, an answer that is not one)
// is never compared, put into a URL or printed.
var release = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// Valid says v is a release version.
func Valid(v string) bool { return release.MatchString(v) }

// Newer says a is a later release than b; false unless both are releases.
func Newer(a, b string) bool {
	if !Valid(a) || !Valid(b) {
		return false
	}
	pa, pb := parts(a), parts(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parts(v string) [3]int {
	var p [3]int
	for i, s := range strings.SplitN(v[1:], ".", 3) {
		p[i], _ = strconv.Atoi(s) // Valid: digits, at most nine
	}
	return p
}
