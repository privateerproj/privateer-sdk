package pluginkit

import (
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
)

// planCatalogSuite is a suite over a catalog with three controls: C01 with
// requirements for "a" and "b", C02 with one for "a" and no objective, and
// C03 with none.
func planCatalogSuite(steps map[string][]gemara.AssessmentStep) *EvaluationSuite {
	cat := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "cat"},
		Controls: []gemara.Control{
			{Id: "C01", Title: "First", Objective: "do it", AssessmentRequirements: []gemara.AssessmentRequirement{
				{Id: "C01.TR01", Text: "one", Applicability: []string{"a"}},
				{Id: "C01.TR02", Text: "two", Applicability: []string{"b"}},
			}},
			{Id: "C02", Title: "Second", AssessmentRequirements: []gemara.AssessmentRequirement{
				{Id: "C02.TR01", Text: "three", Applicability: []string{"a"}},
			}},
			{Id: "C03", Title: "Empty"},
		},
	}
	return &EvaluationSuite{CatalogId: "ns/cat@v1", catalog: cat, source: cat, steps: steps}
}

func TestPlanCatalog(t *testing.T) {
	suite := planCatalogSuite(map[string][]gemara.AssessmentStep{
		"C01.TR01": {gemara.NamedStep("check", step_Pass)},
		"C02.TR01": {step_Pass},
	})
	p := suite.planCatalog("ns/cat", []string{"a"})
	if p.Error != "" || p.Catalog != "ns/cat@v1" || p.Requested != "ns/cat" {
		t.Fatalf("plan = %+v", p)
	}
	var got []string
	for _, r := range p.Requirements {
		got = append(got, r.Control+"/"+r.Requirement+":"+r.Status)
	}
	want := "C01/C01.TR01:runs C01/C01.TR02:not-applicable C02/C02.TR01:invalid"
	if strings.Join(got, " ") != want {
		t.Errorf("requirements = %v\nwant %s", got, want)
	}
	if r := p.Requirements[2]; !strings.Contains(r.Reason, "control has no objective") || r.ControlTitle != "Second" {
		t.Errorf("C02.TR01 = %+v", r)
	}
	if r := p.Requirements[0]; len(r.Steps) != 1 || r.Steps[0] != "check" {
		t.Errorf("C01.TR01 steps = %v", r.Steps)
	}
}

func TestPlanCatalog_NoStepsForAnApplicableRequirement(t *testing.T) {
	suite := planCatalogSuite(map[string][]gemara.AssessmentStep{"C01.TR01": {step_Pass}})
	p := suite.planCatalog("cat", []string{"a", "b"})
	if got := p.Requirements[1]; got.Requirement != "C01.TR02" || got.Status != PlanNoSteps || got.Result != "Unknown" {
		t.Errorf("C01.TR02 = %+v", got)
	}
}

func TestPlanCatalog_Errors(t *testing.T) {
	t.Run("a plugin with no steps for the catalog", func(t *testing.T) {
		p := planCatalogSuite(nil).planCatalog("cat", []string{"a"})
		if p.Error == "" || len(p.Requirements) != 0 {
			t.Errorf("plan = %+v", p)
		}
	})
	t.Run("a catalog with no requirements", func(t *testing.T) {
		cat := getTestCatalogWithNoRequirements()
		suite := &EvaluationSuite{CatalogId: "empty", catalog: cat, source: cat, steps: map[string][]gemara.AssessmentStep{"x": {step_Pass}}}
		if p := suite.planCatalog("empty", []string{"a"}); p.Error == "" {
			t.Errorf("plan = %+v", p)
		}
	})
	t.Run("a catalog with no controls", func(t *testing.T) {
		cat := getEmptyTestCatalog()
		suite := &EvaluationSuite{CatalogId: "none", catalog: cat, source: cat, steps: map[string][]gemara.AssessmentStep{"x": {step_Pass}}}
		if p := suite.planCatalog("none", []string{"a"}); p.Error == "" {
			t.Errorf("plan = %+v", p)
		}
	})
}

// The catalog errors are the ones EvaluationSuite.Evaluate returns for the
// same suite.
func TestPlanCatalog_ErrorsMatchEvaluate(t *testing.T) {
	for name, suite := range map[string]*EvaluationSuite{
		"no steps":        planCatalogSuite(nil),
		"no requirements": {CatalogId: "e", catalog: getTestCatalogWithNoRequirements(), steps: map[string][]gemara.AssessmentStep{"x": {step_Pass}}},
		"no controls":     {CatalogId: "n", catalog: getEmptyTestCatalog(), steps: map[string][]gemara.AssessmentStep{"x": {step_Pass}}},
	} {
		t.Run(name, func(t *testing.T) {
			plan := suite.planCatalog("x", []string{"a"})
			suite.config = setBasicConfig()
			err := suite.Evaluate("svc")
			if err == nil || plan.Error != err.Error() {
				t.Errorf("plan error %q, Evaluate error %v", plan.Error, err)
			}
		})
	}
}

// In benchmark mode the run wraps each step to time it; a plan still names
// the steps the plugin registered.
func TestPlanCatalog_BenchmarkKeepsStepNames(t *testing.T) {
	suite := planCatalogSuite(map[string][]gemara.AssessmentStep{"C01.TR01": {gemara.NamedStep("check", step_Pass), gemara.NamedStep("verify", step_Pass)}})
	suite.config = setBasicConfig()
	suite.config.Benchmark = true
	p := suite.planCatalog("cat", []string{"a"})
	if got := p.Requirements[0].Steps; len(got) != 2 || got[0] != "check" || got[1] != "verify" {
		t.Errorf("steps = %v, want the registered names", got)
	}
	if p.Requirements[0].Status != PlanRuns {
		t.Errorf("status = %s", p.Requirements[0].Status)
	}
}

func TestPlanCatalog_RequirementText(t *testing.T) {
	p := planCatalogSuite(map[string][]gemara.AssessmentStep{"C01.TR01": {step_Pass}}).planCatalog("cat", []string{"a"})
	var texts []string
	for _, r := range p.Requirements {
		texts = append(texts, r.Requirement+"="+r.Text)
	}
	if strings.Join(texts, " ") != "C01.TR01=one C01.TR02=two C02.TR01=three" {
		t.Errorf("texts = %v", texts)
	}
}
