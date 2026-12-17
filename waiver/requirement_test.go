package waiver

import (
	"slices"
	"testing"

	"github.com/privateerproj/privateer-sdk/results"
)

// withRequirements is a failed control whose assessments have these results,
// by requirement ID.
func withRequirements(id string, pairs ...string) results.Control {
	c := control(id, "Failed")
	for i := 0; i < len(pairs); i += 2 {
		c.Assessments = append(c.Assessments, results.Assessment{Requirement: pairs[i], Result: pairs[i+1]})
	}
	return c
}

func forRequirement(id, control, requirement string) Waiver {
	w := waiving(id, control)
	w.Requirement = requirement
	return w
}

func expiredForRequirement(id, control, requirement string) Waiver {
	w := forRequirement(id, control, requirement)
	w.Expires = "2026-01-01"
	return w
}

func TestApply_RequirementWaivers(t *testing.T) {
	two := withRequirements("C1", "C1.1", "Failed", "C1.2", "Failed", "C1.3", "Needs Review")
	for name, tc := range map[string]struct {
		waivers        []Waiver
		level          Level
		state          State
		ids, uncovered []string
	}{
		"none": {state: Unwaived, uncovered: []string{"C1.1", "C1.2"}},
		"one of two": {
			waivers: []Waiver{forRequirement("a", "C1", "C1.1")},
			state:   Unwaived, ids: []string{"a"}, uncovered: []string{"C1.2"},
		},
		"both": {
			waivers: []Waiver{forRequirement("a", "C1", "C1.1"), forRequirement("b", "C1", "C1.2")},
			state:   Waived, ids: []string{"a", "b"},
		},
		"both, but review is needed too": {
			waivers: []Waiver{forRequirement("a", "C1", "C1.1"), forRequirement("b", "C1", "C1.2")},
			level:   LevelNeedsReview, state: Unwaived, ids: []string{"a", "b"}, uncovered: []string{"C1.3"},
		},
		"one has expired": {
			waivers: []Waiver{forRequirement("a", "C1", "C1.1"), expiredForRequirement("b", "C1", "C1.2")},
			state:   Expired, ids: []string{"a", "b"}, uncovered: []string{"C1.2"},
		},
		"an unrelated requirement": {
			waivers: []Waiver{forRequirement("a", "C1", "C9.9")},
			state:   Unwaived, uncovered: []string{"C1.1", "C1.2"},
		},
		"the whole control wins": {
			waivers: []Waiver{forRequirement("a", "C1", "C1.1"), waiving("all", "C1")},
			state:   Waived, ids: []string{"all"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := apply(t, report(two), tc.level, tc.waivers...).Findings[0]

			if got.State != tc.state || !slices.Equal(got.Waivers, tc.ids) || !slices.Equal(got.Uncovered, tc.uncovered) {
				t.Errorf("got %s %v uncovered %v, want %s %v uncovered %v",
					got.State, got.Waivers, got.Uncovered, tc.state, tc.ids, tc.uncovered)
			}
		})
	}
}

// A control can fail with no failing requirement to name. Only a waiver for the
// whole control accepts it.
func TestApply_NoFailingRequirement(t *testing.T) {
	c := withRequirements("C1", "C1.1", "Passed")
	if got := apply(t, report(c), LevelFailed, forRequirement("a", "C1", "C1.1")); got.Unwaived != 1 {
		t.Errorf("a requirement waiver accepted it: %+v", got.Findings)
	}
	if got := apply(t, report(c), LevelFailed, waiving("all", "C1")); got.Waived != 1 {
		t.Errorf("a control waiver did not: %+v", got.Findings)
	}
}
