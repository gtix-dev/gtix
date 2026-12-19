package ticket

import (
	"testing"
	"time"
)

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                "plain",
		"a\x1b[31mred":         "a[31mred",
		"title\x1b]0;x\x07":    "title]0;x",
		"c1 \u009b31m":         "c1 31m",
		"tab\tand\nnewline":    "tab and newline",
		"über ✓ unicode stays": "über ✓ unicode stays",
	} {
		if got := Clean(in, false); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Clean("keeps\nlines\tand tabs\x1b", true); got != "keeps\nlines\tand tabs" {
		t.Errorf("multiline: %q", got)
	}
}

func TestPercentilesUseTheNearestRank(t *testing.T) {
	s := Summarize([]time.Duration{time.Hour, 100 * time.Hour})
	if s.P50 != time.Hour || s.P95 != 100*time.Hour {
		t.Fatalf("p50 %v p95 %v", s.P50, s.P95)
	}
	if one := Summarize([]time.Duration{time.Minute}); one.P50 != time.Minute || one.P95 != time.Minute {
		t.Fatalf("one value: %+v", one)
	}
}
