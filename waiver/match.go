package waiver

import (
	"fmt"
	"slices"
	"time"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/results"
)

// Level is how bad a result has to be before it needs a waiver.
type Level string

const (
	// LevelFailed needs a waiver for failed controls, and for those whose result
	// is unknown, which must not pass for success.
	LevelFailed Level = "failed"
	// LevelNeedsReview also needs one for controls that need review.
	LevelNeedsReview Level = "needs-review"
)

// results lists the result values that need a waiver at this level.
func (l Level) results() ([]string, error) {
	failing := []string{gemara.Failed.String(), gemara.Unknown.String()}
	switch l {
	case LevelFailed, "":
		return failing, nil
	case LevelNeedsReview:
		return append(failing, gemara.NeedsReview.String()), nil
	}
	return nil, fmt.Errorf("unknown level %q: use %s or %s", l, LevelFailed, LevelNeedsReview)
}

// State says what the waivers do for a finding.
type State string

const (
	// Unwaived findings have no waiver.
	Unwaived State = "unwaived"
	// Waived findings are accepted by a waiver that still applies.
	Waived State = "waived"
	// Expired findings were accepted until a date that has passed.
	Expired State = "expired"
)

// Finding is one control of one target that needs attention.
type Finding struct {
	Target  string `json:"target"`
	Catalog string `json:"catalog,omitempty"`
	Control string `json:"control"`
	Name    string `json:"name,omitempty"`
	Result  string `json:"result"`
	Message string `json:"message,omitempty"`
	State   State  `json:"state"`
	// Waivers are the IDs of the waivers that cover the finding, in full or in
	// part.
	Waivers []string `json:"waivers,omitempty"`
	// Uncovered lists the failing requirements that no live waiver covers, when
	// the finding is not waived.
	Uncovered []string `json:"uncovered,omitempty"`
}

// Outcome is a report with the waivers applied. Its JSON field names are a
// stable output contract.
type Outcome struct {
	Findings []Finding `json:"findings"`
	// Blockers are problems that no waiver can accept.
	Blockers []Blocker `json:"blockers,omitempty"`
	// Unused are live waivers that accept nothing in the targets that were
	// checked, so they can probably be removed.
	Unused []Waiver `json:"unused,omitempty"`
	// Expiring are waivers in use that stop applying within Options.WarnWithin.
	Expiring []Waiver `json:"expiring,omitempty"`
	Unwaived int      `json:"unwaived"`
	Waived   int      `json:"waived"`
	Expired  int      `json:"expired"`
}

// Passed reports whether every finding is waived and nothing blocks.
func (o Outcome) Passed() bool { return o.Unwaived == 0 && o.Expired == 0 && len(o.Blockers) == 0 }

// Options controls Apply.
type Options struct {
	// Level is which results need a waiver. Empty means LevelFailed.
	Level Level
	// Now decides which waivers have expired.
	Now time.Time
	// WarnWithin lists in Outcome.Expiring the waivers in use that end within
	// this long. Zero lists none.
	WarnWithin time.Duration
}

// Apply sorts the findings of report into those the waivers in file accept and
// those they do not.
func Apply(report results.Report, file File, opts Options) (Outcome, error) {
	outcome := Outcome{Findings: []Finding{}}
	failing, err := opts.Level.results()
	if err != nil {
		return outcome, err
	}
	for _, target := range report.Targets {
		outcome.Blockers = append(outcome.Blockers, blockers(target, failing)...)
		for _, suite := range target.Suites {
			for _, control := range suite.Controls {
				if !slices.Contains(failing, control.Result) {
					continue
				}
				finding := Finding{
					Target: target.Target, Catalog: suite.Catalog, Control: control.ID,
					Name: control.Name, Result: control.Result, Message: control.Message,
				}
				classify(&finding, failingRequirements(control, failing), file.Waivers, opts.Now)
				outcome.add(finding)
			}
		}
	}
	outcome.Unused, outcome.Expiring = usage(report, file.Waivers, outcome.Findings, opts)
	return outcome, nil
}

func (o *Outcome) add(finding Finding) {
	switch finding.State {
	case Waived:
		o.Waived++
	case Expired:
		o.Expired++
	default:
		o.Unwaived++
	}
	o.Findings = append(o.Findings, finding)
}

// failingRequirements lists the control's requirements whose result needs a
// waiver.
func failingRequirements(control results.Control, failing []string) []string {
	var out []string
	for _, a := range control.Assessments {
		if slices.Contains(failing, a.Result) && !slices.Contains(out, a.Requirement) {
			out = append(out, a.Requirement)
		}
	}
	return out
}

// classify decides what the waivers do for a finding, whose failing
// requirements are given. A waiver without a requirement accepts the whole
// control. Waivers naming requirements accept it only when between them they
// cover every failing one. What no live waiver accepts but expired ones would
// have is expired, so the report says why it started to fail.
func classify(finding *Finding, requirements []string, waivers []Waiver, now time.Time) {
	var live, expired []Waiver
	for _, w := range waivers {
		if !w.AppliesTo(finding.Target, finding.Catalog, finding.Control) {
			continue
		}
		if w.Expired(now) {
			expired = append(expired, w)
		} else {
			live = append(live, w)
		}
	}
	accepted, ids, uncovered := cover(requirements, live)
	if accepted {
		finding.State, finding.Waivers = Waived, ids
		return
	}
	finding.Uncovered = uncovered
	if once, allIDs, _ := cover(requirements, append(slices.Clone(live), expired...)); once {
		finding.State, finding.Waivers = Expired, allIDs
		return
	}
	finding.State, finding.Waivers = Unwaived, ids
}

// cover reports whether waivers accept a control with these failing
// requirements, which waivers take part, and which requirements are left.
func cover(requirements []string, waivers []Waiver) (accepted bool, ids, uncovered []string) {
	for _, w := range waivers {
		if w.Requirement == "" {
			return true, []string{w.ID}, nil
		}
	}
	for _, requirement := range requirements {
		i := slices.IndexFunc(waivers, func(w Waiver) bool { return w.Requirement == requirement })
		if i < 0 {
			uncovered = append(uncovered, requirement)
		} else if !slices.Contains(ids, waivers[i].ID) {
			ids = append(ids, waivers[i].ID)
		}
	}
	// A control with no failing requirement has nothing a requirement waiver
	// can accept.
	return len(requirements) > 0 && len(uncovered) == 0, ids, uncovered
}
