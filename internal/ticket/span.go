package ticket

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// ParseSpan reads a positive duration that may count days (90d) and weeks (2w) besides Go's
// units (12h, 30m, 1h30m).
func ParseSpan(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	for unit, d := range map[string]time.Duration{"d": 24 * time.Hour, "w": 7 * 24 * time.Hour} {
		if n, ok := strings.CutSuffix(s, unit); ok {
			if i, err := strconv.ParseInt(n, 10, 64); err == nil && i > 0 && i <= math.MaxInt64/int64(d) {
				return time.Duration(i) * d, nil
			}
			return 0, fmt.Errorf("%q is no duration (e.g. 90d, 2w, 12h)", s)
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("%q is no duration (e.g. 90d, 2w, 12h)", s)
	}
	return d, nil
}
