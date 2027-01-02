package waiver

import (
	"slices"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/results"
)

// BlockerKind says why something cannot be waived.
type BlockerKind string

const (
	// Unreadable is a target whose results are not known.
	Unreadable BlockerKind = "unreadable"
	// Corrupted is a suite that could not undo a change it made.
	Corrupted BlockerKind = "corrupted"
	// SuiteFailed is a suite that failed with no control to show for it.
	SuiteFailed BlockerKind = "suite-failed"
)

// Blocker is a problem with a run that fails a check whatever is waived. A
// waiver accepts a finding about a target; it cannot accept not knowing what
// was found, or a target left modified.
type Blocker struct {
	Kind    BlockerKind `json:"kind"`
	Target  string      `json:"target"`
	Catalog string      `json:"catalog,omitempty"`
	Detail  string      `json:"detail,omitempty"`
}

// blockers lists what about this target no waiver can accept.
func blockers(target results.Target, failing []string) []Blocker {
	if len(target.Suites) == 0 && slices.Contains(failing, target.Result) {
		return []Blocker{{Kind: Unreadable, Target: target.Target, Detail: target.Note}}
	}
	var out []Blocker
	for _, suite := range target.Suites {
		switch {
		case suite.Corrupted:
			out = append(out, Blocker{Kind: Corrupted, Target: target.Target, Catalog: suite.Catalog})
		case failedOnItsOwn(suite) && slices.Contains(failing, suite.Result):
			out = append(out, Blocker{Kind: SuiteFailed, Target: target.Target, Catalog: suite.Catalog, Detail: suite.Result})
		}
	}
	return out
}

// failedOnItsOwn reports whether the suite's result is one none of its controls
// shows. results counts such a suite once on top of its controls.
func failedOnItsOwn(suite results.Suite) bool {
	total := 0
	for result, n := range suite.Counts {
		if result != gemara.NotRun.String() {
			total += n
		}
	}
	shown := 0
	for _, control := range suite.Controls {
		if control.Result != gemara.NotRun.String() {
			shown++
		}
	}
	return total > shown
}
