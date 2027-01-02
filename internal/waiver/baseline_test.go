package waiver

import (
	"slices"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/results"
)

var options = BaselineOptions{Reason: "existing", Expires: "2027-03-01", Owner: "@team"}

// scopes describes each waiver as target/catalog/control/requirement.
func scopes(waivers []Waiver) []string {
	out := []string{}
	for _, w := range waivers {
		out = append(out, strings.Join([]string{w.Target, w.Catalog, w.Control, w.Requirement}, "/"))
	}
	return out
}

func TestBaseline_AcceptsEveryUnwaivedFinding(t *testing.T) {
	file := File{Version: 1, Waivers: []Waiver{waiving("kept", "C1")}}
	r := report(control("C1", "Failed"), control("C2", "Failed"), control("C3", "Passed"), control("C4", "Unknown"))

	added, err := Baseline(apply(t, r, LevelFailed, file.Waivers...), &file, options, today)

	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	if want := []string{"repo/osps/C2/", "repo/osps/C4/"}; !slices.Equal(scopes(added), want) {
		t.Errorf("added %v, want %v", scopes(added), want)
	}
	if len(file.Waivers) != 3 || added[0].Reason != "existing" || added[0].Owner != "@team" || added[0].Created != "2026-12-15" {
		t.Errorf("file = %+v", file.Waivers)
	}
	if err := file.Validate(); err != nil {
		t.Errorf("the baseline is not a valid file: %v", err)
	}
	// What it was taken from now passes.
	if after := apply(t, r, LevelFailed, file.Waivers...); !after.Passed() {
		t.Errorf("still failing after a baseline: %v", states(after))
	}
}

func TestBaseline_PerRequirement(t *testing.T) {
	two := withRequirements("C1", "C1.1", "Failed", "C1.2", "Failed")
	file := New()
	opts := options
	opts.PerRequirement = true

	added, err := Baseline(apply(t, report(two, control("C2", "Failed")), LevelFailed), &file, opts, today)

	if err != nil {
		t.Fatalf("Baseline: %v", err)
	}
	// A control with no requirement to name is accepted whole.
	want := []string{"repo/osps/C1/C1.1", "repo/osps/C1/C1.2", "repo/osps/C2/"}
	if !slices.Equal(scopes(added), want) {
		t.Errorf("added %v, want %v", scopes(added), want)
	}
	three := withRequirements("C1", "C1.1", "Failed", "C1.2", "Failed", "C1.3", "Failed")
	if after := apply(t, report(three), LevelFailed, file.Waivers...); after.Unwaived != 1 {
		t.Errorf("a new failing requirement was accepted: %v", states(after))
	}
}

func TestBaseline_DoesNotRenewExpired(t *testing.T) {
	old := waiving("old", "C1")
	old.Expires = "2026-01-01"
	file := File{Version: 1, Waivers: []Waiver{old}}

	added, err := Baseline(apply(t, report(control("C1", "Failed")), LevelFailed, old), &file, options, today)

	if err != nil || len(added) != 0 || len(file.Waivers) != 1 {
		t.Errorf("added %v, %v", scopes(added), err)
	}
}

func TestBaseline_OneWaiverForARepeatedControl(t *testing.T) {
	file := New()
	added, err := Baseline(apply(t, report(control("C1", "Failed"), control("C1", "Failed")), LevelFailed), &file, options, today)
	if err != nil || len(added) != 1 {
		t.Errorf("added %v, %v", scopes(added), err)
	}
}

// A run that is not fully known is not a baseline, and nothing is half added.
func TestBaseline_Refusals(t *testing.T) {
	blocked := apply(t, results.Report{Targets: []results.Target{
		{Target: "down", Result: "Unknown", Suites: []results.Suite{}},
		report(control("C1", "Failed")).Targets[0],
	}}, LevelFailed)
	open := apply(t, report(control("C1", "Failed"), control("C2", "Failed")), LevelFailed)

	for name, tc := range map[string]struct {
		outcome Outcome
		change  func(*BaselineOptions)
		want    string
	}{
		"a blocker":         {outcome: blocked, want: `target "down" is unreadable`},
		"no reason":         {outcome: open, change: func(o *BaselineOptions) { o.Reason = "" }, want: "reason is required"},
		"an expiry gone by": {outcome: open, change: func(o *BaselineOptions) { o.Expires = "2026-01-01" }, want: "in the past"},
	} {
		file := New()
		opts := options
		if tc.change != nil {
			tc.change(&opts)
		}
		added, err := Baseline(tc.outcome, &file, opts, today)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
		if len(added) != 0 || len(file.Waivers) != 0 {
			t.Errorf("%s: added %v", name, scopes(file.Waivers))
		}
	}
}
