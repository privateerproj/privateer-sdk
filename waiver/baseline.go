package waiver

import (
	"fmt"
	"slices"
	"time"
)

// BaselineOptions is what Baseline records on each waiver it adds.
type BaselineOptions struct {
	// Reason and Expires are required.
	Reason  string
	Expires string
	Owner   string
	// PerRequirement adds one waiver per failing requirement instead of one per
	// control, so that a requirement that starts failing later in the same
	// control is still reported.
	PerRequirement bool
}

// Baseline adds to file the waivers that accept every unwaived finding of
// outcome, so a project that already has failures can start failing on new
// ones only. It returns those it added.
//
// It adds nothing when something in the outcome blocks: a baseline taken from
// a run that is not fully known would accept what nobody has seen. Expired
// findings are not renewed, since accepting a risk again is a decision about
// that one waiver.
func Baseline(outcome Outcome, file *File, opts BaselineOptions, now time.Time) ([]Waiver, error) {
	if len(outcome.Blockers) > 0 {
		b := outcome.Blockers[0]
		return nil, fmt.Errorf("target %q is %s; fix it and run again before taking a baseline", b.Target, b.Kind)
	}
	next := File{Version: file.Version, Waivers: slices.Clone(file.Waivers)}
	var added []Waiver
	for _, finding := range outcome.Findings {
		if finding.State != Unwaived {
			continue
		}
		requirements := []string{""}
		if opts.PerRequirement && len(finding.Uncovered) > 0 {
			requirements = finding.Uncovered
		}
		for _, requirement := range requirements {
			w := Waiver{
				Target: finding.Target, Catalog: finding.Catalog, Control: finding.Control,
				Requirement: requirement, Reason: opts.Reason, Owner: opts.Owner, Expires: opts.Expires,
			}
			// A run can list one control twice; one waiver accepts both.
			if next.covers(w, now) {
				continue
			}
			w, err := next.Add(w, now)
			if err != nil {
				return nil, fmt.Errorf("waiving %s of %s: %w", finding.Control, finding.Target, err)
			}
			added = append(added, w)
		}
	}
	file.Waivers = next.Waivers
	return added, nil
}

// covers reports whether a live waiver already has w's scope.
func (f File) covers(w Waiver, now time.Time) bool {
	return slices.ContainsFunc(f.Waivers, func(other Waiver) bool {
		return !other.Expired(now) && other.sameScope(w)
	})
}
