package waiver

import (
	"reflect"
	"testing"

	"github.com/privateerproj/privateer-sdk/results"
)

// Every control waived must still not pass a run whose state is not known.
func TestApply_Blockers(t *testing.T) {
	everything := waiving("all", "C1")
	everything.Target = AnyTarget

	for name, tc := range map[string]struct {
		target results.Target
		want   []Blocker
	}{
		"results that could not be read": {
			target: results.Target{Target: "repo", Result: "Unknown", Note: "no results", Suites: []results.Suite{}},
			want:   []Blocker{{Kind: Unreadable, Target: "repo", Detail: "no results"}},
		},
		"a corrupted suite": {
			target: results.Target{Target: "repo", Suites: []results.Suite{{
				Catalog: "osps", Result: "Passed", Corrupted: true,
				Counts: map[string]int{"Failed": 2}, Controls: []results.Control{control("C1", "Failed")},
			}}},
			want: []Blocker{{Kind: Corrupted, Target: "repo", Catalog: "osps"}},
		},
		"a suite that failed before evaluating": {
			target: results.Target{Target: "repo", Suites: []results.Suite{{
				Catalog: "osps", Result: "Unknown", Counts: map[string]int{"Unknown": 1}, Controls: []results.Control{},
			}}},
			want: []Blocker{{Kind: SuiteFailed, Target: "repo", Catalog: "osps", Detail: "Unknown"}},
		},
		"a suite failing through its controls": {
			target: results.Target{Target: "repo", Suites: []results.Suite{{
				Catalog: "osps", Result: "Failed", Counts: map[string]int{"Failed": 1},
				Controls: []results.Control{control("C1", "Failed")},
			}}},
		},
		"a suite that passed": {
			target: results.Target{Target: "repo", Suites: []results.Suite{{
				Catalog: "osps", Result: "Passed", Counts: map[string]int{"Passed": 1},
				Controls: []results.Control{control("C1", "Passed")},
			}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := apply(t, results.Report{Targets: []results.Target{tc.target}}, LevelFailed, everything)

			if !reflect.DeepEqual(got.Blockers, tc.want) {
				t.Errorf("blockers = %+v, want %+v", got.Blockers, tc.want)
			}
			if got.Passed() != (tc.want == nil) {
				t.Errorf("Passed = %t with blockers %v", got.Passed(), got.Blockers)
			}
		})
	}
}
