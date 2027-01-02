package pluginkit

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/config"
)

// planFixture is an orchestrator offering catalogs cat-a and cat-b, each
// with requirement CCC.Core.C01.TR01 for tlp-green and tlp-amber, whose
// loader and steps fail the test if anything runs them.
func planFixture(t *testing.T, catalogs, applicability []string) *EvaluationOrchestrator {
	t.Helper()
	cfg := setBasicConfig()
	cfg.Policy.ControlCatalogs = catalogs
	cfg.Policy.Applicability = applicability
	forbidden := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		t.Error("Plan ran a step")
		return gemara.Failed, "", gemara.Undetermined
	}
	o := &EvaluationOrchestrator{PluginName: "test-plugin", PluginVersion: "1.2.3", config: cfg}
	o.AddLoader(func(*config.Config) (any, error) {
		t.Error("Plan ran the loader")
		return nil, errors.New("no")
	})
	for _, id := range []string{"cat-a", "cat-b"} {
		cat := getTestCatalogWithID(id)
		o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: id, catalog: cat, source: cat, config: cfg,
			loader: func(*config.Config) (any, error) {
				t.Error("Plan ran a suite loader")
				return nil, nil
			},
			steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {gemara.NamedStep("check", forbidden)}}})
	}
	return o
}

func TestPlan(t *testing.T) {
	o := planFixture(t, []string{"cat-b", "cat-a"}, []string{"tlp-green"})
	p, err := o.Plan()
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if p.Plugin != "test-plugin" || p.PluginVersion != "1.2.3" || p.Target != "test-service" || p.Error != "" {
		t.Errorf("plan header = %+v", p)
	}
	if !slices.Equal(p.Requested, []string{"cat-b", "cat-a"}) || !slices.Equal(p.Available, []string{"cat-a", "cat-b"}) || !slices.Equal(p.Applicability, []string{"tlp-green"}) {
		t.Errorf("requested %v, available %v, applicability %v", p.Requested, p.Available, p.Applicability)
	}
	var got []string
	for _, c := range p.Catalogs {
		for _, r := range c.Requirements {
			got = append(got, c.Catalog+"/"+r.Requirement+":"+r.Status)
		}
	}
	if want := []string{"cat-b/CCC.Core.C01.TR01:runs", "cat-a/CCC.Core.C01.TR01:runs"}; !slices.Equal(got, want) {
		t.Errorf("catalogs = %v, want %v (in request order)", got, want)
	}
	if len(o.Evaluation_Suites) != 0 {
		t.Errorf("Plan recorded %d evaluated suites", len(o.Evaluation_Suites))
	}
}

func TestPlan_SkippedCatalogs(t *testing.T) {
	o := planFixture(t, []string{"cat-a", "nope", "cat-a"}, []string{"tlp-green"})
	p, err := o.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Catalogs) != 1 || p.Catalogs[0].Catalog != "cat-a" {
		t.Errorf("catalogs = %+v", p.Catalogs)
	}
	want := []SkippedCatalog{{Requested: "nope", Reason: "not found"}, {Requested: "cat-a", Reason: "duplicate", Matches: []string{"cat-a"}}}
	if len(p.Skipped) != 2 || p.Skipped[0].Reason != want[0].Reason || p.Skipped[1].Reason != want[1].Reason || !slices.Equal(p.Skipped[1].Matches, want[1].Matches) {
		t.Errorf("skipped = %+v, want %+v", p.Skipped, want)
	}
}

func TestPlan_NoRequestedCatalogMatches(t *testing.T) {
	o := planFixture(t, []string{"nope", "other"}, []string{"tlp-green"})
	p, err := o.Plan()
	if err == nil || p.Error != err.Error() || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v, plan error = %q", err, p.Error)
	}
	if len(p.Catalogs) != 0 || len(p.Skipped) != 2 || len(p.Available) != 2 {
		t.Errorf("plan = %+v", p)
	}
}

// An applicability that matches no requirement stops Mobilize; the plan
// still lists the requirements, all Not Applicable, so it shows what they
// apply to.
func TestPlan_ApplicabilityMatchesNothing(t *testing.T) {
	o := planFixture(t, []string{"cat-a"}, []string{"maturity-9"})
	p, err := o.Plan()
	if err == nil || p.Error != err.Error() || !strings.Contains(err.Error(), "maturity-9") {
		t.Fatalf("err = %v, plan error = %q", err, p.Error)
	}
	if len(p.Catalogs) != 1 || p.Catalogs[0].Requirements[0].Status != PlanNotApplicable ||
		!strings.Contains(p.Catalogs[0].Requirements[0].Reason, "applies to tlp-green, tlp-amber") {
		t.Errorf("catalogs = %+v", p.Catalogs)
	}
}

func TestPlan_StopsWhereMobilizeStops(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(o *EvaluationOrchestrator)
	}{
		{"a config error", func(o *EvaluationOrchestrator) { o.config.Error = errors.New("bad config") }},
		{"no catalogs requested", func(o *EvaluationOrchestrator) { o.config.Policy.ControlCatalogs = nil }},
		{"no suites", func(o *EvaluationOrchestrator) { o.possibleSuites = nil }},
		{"no plugin name", func(o *EvaluationOrchestrator) { o.PluginName = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := planFixture(t, []string{"cat-a"}, []string{"tlp-green"})
			tc.setup(o)
			p, err := o.Plan()
			if err == nil || p.Error != err.Error() {
				t.Fatalf("err = %v, plan error = %q", err, p.Error)
			}

			// Mobilize stops with the same error. It checks the names after
			// loading the payload, so its loaders here are harmless.
			o2 := planFixture(t, []string{"cat-a"}, []string{"tlp-green"})
			o2.loader = func(*config.Config) (any, error) { return nil, nil }
			for _, suite := range o2.possibleSuites {
				suite.loader = nil
			}
			tc.setup(o2)
			if merr := o2.Mobilize(); merr == nil || merr.Error() != err.Error() {
				t.Errorf("Mobilize err = %v, Plan err = %v", merr, err)
			}
		})
	}
}

func TestPlan_LeavesTheOrchestratorAsItWas(t *testing.T) {
	o := planFixture(t, []string{"cat-a"}, []string{"tlp-green"})
	cm := &ChangeManager{}
	o.AddChangeManager(cm)
	if _, err := o.Plan(); err != nil {
		t.Fatal(err)
	}
	if o.Payload != nil || o.Evaluation_Suites != nil || cm.logger != nil || cm.permitted {
		t.Errorf("Plan changed the orchestrator: payload %v, suites %v, change manager %+v", o.Payload, o.Evaluation_Suites, cm)
	}
}

// With invasive on, a run would permit the change manager; a plan must not,
// and must apply no change.
func TestPlan_InvasiveDoesNotPermitChanges(t *testing.T) {
	o := planFixture(t, []string{"cat-a", "cat-b"}, []string{"tlp-green"})
	o.config.Invasive = true
	applied := 0
	change := Change{Description: "push a commit", TargetName: "repo"}
	change.AddFunctions(func(any) (any, error) { applied++; return nil, nil }, func(any) error { return nil })
	cm := &ChangeManager{}
	cm.AddChange("push", change)
	o.AddChangeManager(cm)

	if _, err := o.Plan(); err != nil {
		t.Fatal(err)
	}
	if cm.permitted || cm.Permitted() || cm.logger != nil || applied != 0 {
		t.Errorf("Plan touched the change manager: permitted %v, logger %v, applied %d", cm.permitted, cm.logger, applied)
	}
	for _, suite := range o.possibleSuites {
		if suite.changeManager != nil {
			t.Errorf("Plan attached the change manager to %s", suite.CatalogId)
		}
	}
	if ok, _ := cm.Apply("push", "repo", nil); ok || applied != 0 {
		t.Errorf("after a plan the change manager applies changes")
	}
}

// A policy may name an applicability group by its title. The plan matches it
// as the run does, for a catalog after one that matches nothing too.
func TestPlan_ApplicabilityGroupTitle(t *testing.T) {
	green := func(id string) *gemara.ControlCatalog {
		return titled(catalogUsing(id, "tlp-green"), "tlp-green", "TLP Green")
	}
	fixture := func(catalogs ...*gemara.ControlCatalog) *EvaluationOrchestrator {
		o := orchestratorWith([]string{"TLP Green"}, nil, catalogs...)
		o.PluginName, o.config.ServiceName = "p", "s"
		for _, suite := range o.possibleSuites {
			suite.steps = map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step_Pass}}
		}
		return o
	}
	o := fixture(green("cat-a"))
	p, err := o.Plan()
	if err != nil {
		t.Fatal(err)
	}
	if len(p.UnusedApplicability) != 0 || p.Count(PlanRuns) != 1 {
		t.Errorf("unused %v, %d run; want the title to match", p.UnusedApplicability, p.Count(PlanRuns))
	}

	o = fixture(catalogUsing("cat-x", "other"), green("cat-a"))
	p, err = o.Plan()
	if err == nil || len(p.Catalogs) != 2 {
		t.Fatalf("plan has %d catalogs, err %v; want both and the applicability error", len(p.Catalogs), err)
	}
	if p.Catalogs[0].Count(PlanNotApplicable) != 1 || p.Catalogs[1].Count(PlanRuns) != 1 {
		t.Errorf("catalogs = %+v; want only cat-x not applicable", p.Catalogs)
	}
}
