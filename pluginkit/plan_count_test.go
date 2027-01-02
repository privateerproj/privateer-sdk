package pluginkit

import "testing"

func TestPlanCount(t *testing.T) {
	reqs := func(statuses ...string) []RequirementPlan {
		var out []RequirementPlan
		for _, s := range statuses {
			out = append(out, RequirementPlan{Status: s})
		}
		return out
	}
	p := Plan{Catalogs: []CatalogPlan{
		{Requirements: reqs(PlanRuns, PlanRuns, PlanNotApplicable)},
		{Requirements: reqs(PlanInvalid, PlanRuns)},
		{Error: "broken"},
	}}
	for status, want := range map[string]int{PlanRuns: 3, PlanNotApplicable: 1, PlanNoSteps: 0, PlanInvalid: 1, "other": 0} {
		if got := p.Count(status); got != want {
			t.Errorf("Count(%s) = %d, want %d", status, got, want)
		}
	}
	if got := p.Catalogs[0].Count(PlanRuns); got != 2 {
		t.Errorf("catalog Count = %d", got)
	}
	total := 0
	for _, s := range PlanStatuses {
		total += p.Count(s)
	}
	if total != 5 {
		t.Errorf("the statuses cover %d of 5 requirements", total)
	}
}
