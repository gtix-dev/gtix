package cli

import (
	"errors"
	"reflect"
	"testing"

	"gtix.dev/internal/monitor"
)

// What the monitor learns from a gtix command's output, for outputs gtix prints.
func TestActResult(t *testing.T) {
	failed := errors.New("exit status 1")
	saved := "gtix: saved, not committed yet (the next change or `gtix sync` commits it): git commit: exit status 128\n" +
		"git signs commits with /k: load it into your ssh-agent (ssh-add /k), then run `gtix sync`\n"
	for _, c := range []struct {
		name string
		args []string
		out  string
		err  error
		want monitor.ActResult
	}{
		{"quiet", []string{"approve", "r"}, "", nil, monitor.ActResult{}},
		{"note", []string{"review", "c"}, "P2 c [in_review] Third step\ngtix: note: c: linked commit 0123456789ab is not on the current branch (main)\n", nil,
			monitor.ActResult{Out: "P2 c [in_review] Third step\ngtix: note: c: linked commit 0123456789ab is not on the current branch (main)\n",
				Notes: []string{"c: linked commit 0123456789ab is not on the current branch (main)"}}},
		{"two notes", []string{"close", "c"}, "gtix: note: one\n  gtix: note: two  \n", nil,
			monitor.ActResult{Out: "gtix: note: one\n  gtix: note: two  \n", Notes: []string{"one", "two"}}},
		{"create", []string{"create", "--", "x"}, "gtix: a joins scope x\na\n", nil, monitor.ActResult{Out: "gtix: a joins scope x\na\n", CreatedID: "a"}},
		{"create bare", []string{"create", "--", "x"}, "a\n", nil, monitor.ActResult{Out: "a\n", CreatedID: "a"}},
		{"not create", []string{"review", "c"}, "P2 c [in_review] Third step\n", nil, monitor.ActResult{Out: "P2 c [in_review] Third step\n"}},
		{"saved", []string{"approve", "r"}, saved, failed, monitor.ActResult{Out: saved, Saved: true}},
		{"saved, said by the error", []string{"approve", "r"}, " \n", errors.New("gtix: saved, not committed yet"), monitor.ActResult{Out: " \n", Saved: true}},
		{"saved text without a failure", []string{"approve", "r"}, saved, nil, monitor.ActResult{Out: saved}},
		{"failed", []string{"approve", "r"}, "gtix: r is closed\n", failed, monitor.ActResult{Out: "gtix: r is closed\n"}},
	} {
		if got := actResult(c.args, c.out, c.err); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
