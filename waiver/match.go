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
}

// Outcome is a report with the waivers applied. Its JSON field names are a
// stable output contract.
type Outcome struct {
	Findings []Finding `json:"findings"`
	Unwaived int       `json:"unwaived"`
	Waived   int       `json:"waived"`
	Expired  int       `json:"expired"`
}

// Passed reports whether every finding is waived.
func (o Outcome) Passed() bool { return o.Unwaived == 0 && o.Expired == 0 }

// Options controls Apply.
type Options struct {
	// Level is which results need a waiver. Empty means LevelFailed.
	Level Level
	// Now decides which waivers have expired.
	Now time.Time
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
		for _, suite := range target.Suites {
			for _, control := range suite.Controls {
				if !slices.Contains(failing, control.Result) {
					continue
				}
				finding := Finding{
					Target: target.Target, Catalog: suite.Catalog, Control: control.ID,
					Name: control.Name, Result: control.Result, Message: control.Message,
				}
				finding.State, finding.Waivers = classify(finding, file.Waivers, opts.Now)
				outcome.add(finding)
			}
		}
	}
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

// classify decides what the waivers do for a finding. A live waiver outranks an
// expired one for the same control.
func classify(finding Finding, waivers []Waiver, now time.Time) (State, []string) {
	var expired []string
	for _, w := range waivers {
		if w.Requirement != "" || !w.AppliesTo(finding.Target, finding.Catalog, finding.Control) {
			continue
		}
		if !w.Expired(now) {
			return Waived, []string{w.ID}
		}
		expired = append(expired, w.ID)
	}
	if len(expired) > 0 {
		return Expired, expired
	}
	return Unwaived, nil
}
