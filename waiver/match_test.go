package waiver

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/results"
)

// report builds a one-target report with one suite.
func report(controls ...results.Control) results.Report {
	counts := map[string]int{}
	for _, c := range controls {
		counts[c.Result]++
	}
	return results.Report{Targets: []results.Target{{
		Target: "repo",
		Suites: []results.Suite{{Catalog: "osps", Result: "Passed", Counts: counts, Controls: controls}},
	}}}
}

func control(id, result string) results.Control {
	return results.Control{ID: id, Name: "name of " + id, Result: result, Message: "message of " + id}
}

func waiving(id, control string) Waiver {
	return Waiver{ID: id, Target: "repo", Control: control, Reason: "r", Expires: "2027-01-31"}
}

// states lists "control=state" for each finding.
func states(o Outcome) []string {
	out := []string{}
	for _, f := range o.Findings {
		out = append(out, f.Control+"="+string(f.State))
	}
	return out
}

func apply(t *testing.T, r results.Report, level Level, waivers ...Waiver) Outcome {
	t.Helper()
	outcome, err := Apply(r, File{Waivers: waivers}, Options{Level: level, Now: today})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return outcome
}

func TestApply_LevelChoosesFindings(t *testing.T) {
	r := report(control("f", "Failed"), control("u", "Unknown"), control("n", "Needs Review"),
		control("p", "Passed"), control("a", "Not Applicable"), control("x", "Not Run"))
	for level, want := range map[Level][]string{
		"":               {"f=unwaived", "u=unwaived"},
		LevelFailed:      {"f=unwaived", "u=unwaived"},
		LevelNeedsReview: {"f=unwaived", "u=unwaived", "n=unwaived"},
	} {
		if got := states(apply(t, r, level)); !slices.Equal(got, want) {
			t.Errorf("level %q: %v, want %v", level, got, want)
		}
	}
	if _, err := Apply(r, New(), Options{Level: "warning"}); err == nil || !strings.Contains(err.Error(), "warning") {
		t.Errorf("an unknown level: err = %v", err)
	}
}

func TestApply_WholeControlWaivers(t *testing.T) {
	old := waiving("W-old", "C2")
	old.Expires = "2026-01-01"
	renewed := waiving("W-new", "C3")
	stale := waiving("W-stale", "C3")
	stale.Expires = "2026-01-01"

	got := apply(t, report(control("C1", "Failed"), control("C2", "Failed"), control("C3", "Failed"), control("C4", "Failed")),
		LevelFailed, waiving("W-1", "C1"), old, stale, renewed)

	want := []string{"C1=waived", "C2=expired", "C3=waived", "C4=unwaived"}
	if !slices.Equal(states(got), want) {
		t.Errorf("states = %v, want %v", states(got), want)
	}
	if got.Waived != 2 || got.Expired != 1 || got.Unwaived != 1 || got.Passed() {
		t.Errorf("counts = %d/%d/%d", got.Waived, got.Expired, got.Unwaived)
	}
	first := Finding{Target: "repo", Catalog: "osps", Control: "C1", Name: "name of C1", Result: "Failed",
		Message: "message of C1", State: Waived, Waivers: []string{"W-1"}}
	if !reflect.DeepEqual(got.Findings[0], first) {
		t.Errorf("finding = %+v, want %+v", got.Findings[0], first)
	}
}

func TestApply_PassesWhenAllIsWaived(t *testing.T) {
	got := apply(t, report(control("C1", "Failed"), control("C2", "Passed")), LevelFailed, waiving("W-1", "C1"))
	if !got.Passed() {
		t.Errorf("want a pass, got %+v", got)
	}
}
