package ticket

import "slices"

// Transition is one status change of the workflow, as the CLI and the monitor offer it.
type Transition struct {
	Name        string   // the command: start, stop, review, ...
	From        []Status // the statuses it applies to; nil: any but To
	To          Status
	NeedsReason bool // the log entry must say why
	Review      bool // a verdict on reviewed work: logged as KindReview
}

// The transitions of the workflow.
var (
	Start   = Transition{Name: "start", From: []Status{Open}, To: InProgress}
	Stop    = Transition{Name: "stop", From: []Status{InProgress}, To: Open}
	Review  = Transition{Name: "review", From: []Status{InProgress}, To: InReview}
	Approve = Transition{Name: "approve", From: []Status{InReview}, To: Closed, Review: true}
	Reject  = Transition{Name: "reject", From: []Status{InReview}, To: InProgress, NeedsReason: true, Review: true}
	Close   = Transition{Name: "close", To: Closed, NeedsReason: true}
	Reopen  = Transition{Name: "reopen", From: []Status{Closed}, To: Open}
)

// Allows reports whether a ticket in status s can take the transition.
func (tr Transition) Allows(s Status) bool {
	return s != tr.To && (tr.From == nil || slices.Contains(tr.From, s))
}
