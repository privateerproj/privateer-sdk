package pluginkit

import (
	"errors"

	"github.com/gemaraproj/go-gemara"
	"github.com/privateerproj/privateer-sdk/shared"
)

// ExitCodeFor maps the outcome of EvaluationOrchestrator.Mobilize into a
// canonical privateer exit code. Plugin authors call this from Start:
//
//	func (p *Plugin) Start() (int, error) {
//	    err := p.orchestrator.Mobilize()
//	    return pluginkit.ExitCodeFor(p.orchestrator, err), err
//	}
//
// A non-nil error wrapping ErrRuntime → InternalError; ErrDevBug → BadUsage;
// any other non-nil error → InternalError. With nil error, a suite in a
// corrupted state → InternalError; suite results containing
// Failed/NeedsReview/Unknown → TestFail; otherwise TestPass.
func ExitCodeFor(orch *EvaluationOrchestrator, mobilizeErr error) int {
	if mobilizeErr != nil {
		if errors.Is(mobilizeErr, ErrDevBug) {
			return shared.BadUsage
		}
		return shared.InternalError
	}
	if orch == nil {
		return shared.TestPass
	}
	// Corruption outranks every assessment result, so check all suites
	// first: a late failure (failed revert) leaves Result at its aggregate
	// — e.g. Passed — and Mobilize logs the per-suite CORRUPTION_FOUND
	// without returning it, so this flag is the only way the outcome
	// reaches the exit code. Exit as CORRUPTION_FOUND itself would
	// classify (it wraps ErrRuntime → InternalError): the run must not
	// look like a clean pass, or even a mere test failure, when the
	// target may need manual repair.
	for _, suite := range orch.Evaluation_Suites {
		if suite.CorruptedState {
			return shared.InternalError
		}
	}
	for _, suite := range orch.Evaluation_Suites {
		switch suite.Result {
		case gemara.Failed, gemara.NeedsReview, gemara.Unknown:
			return shared.TestFail
		}
	}
	return shared.TestPass
}
