package pluginkit

import (
	"slices"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
)

func planAssessment(applicability []string, steps ...gemara.AssessmentStep) *gemara.AssessmentLog {
	return &gemara.AssessmentLog{
		Requirement:   gemara.EntryMapping{EntryId: "C01.TR01"},
		Description:   "objective",
		Applicability: applicability,
		Steps:         steps,
	}
}

var planControl = &gemara.ControlEvaluation{Name: "Encrypt data", Control: gemara.EntryMapping{EntryId: "C01"}}

func TestPlanRequirement(t *testing.T) {
	named := gemara.NamedStep("checkTLS", step_Pass)
	for _, tc := range []struct {
		name          string
		assessment    *gemara.AssessmentLog
		invalid       string
		configured    []string
		status        string
		result        string
		reasonContain string
	}{
		{"applies with steps", planAssessment([]string{"a"}, named), "", []string{"a"}, PlanRuns, "", ""},
		{"applies through one of several values", planAssessment([]string{"x", "b"}, named), "", []string{"a", "b"}, PlanRuns, "", ""},
		{"applies to nothing requested", planAssessment([]string{"x"}, named), "", []string{"a", "b"}, PlanNotApplicable, "Not Applicable", "applies to x; the run requests a, b"},
		{"no applicability configured", planAssessment([]string{"x"}, named), "", nil, PlanNotApplicable, "Not Applicable", "the run requests nothing"},
		{"applies with no steps", planAssessment([]string{"a"}), "", []string{"a"}, PlanNoSteps, "Unknown", "no steps"},
		{"applies with a nil step", planAssessment([]string{"a"}, named, nil), "", []string{"a"}, PlanNoSteps, "Unknown", "is nil"},
		{"no steps and not applicable", planAssessment([]string{"x"}), "", []string{"a"}, PlanNotApplicable, "Not Applicable", ""},
		{"invalid and applicable", planAssessment([]string{"a"}, named), "control has no objective", []string{"a"}, PlanInvalid, "Failed", "control has no objective"},
		{"invalid and not applicable", planAssessment(nil, named), "requirement has no applicability", []string{"a"}, PlanInvalid, "Failed", "no applicability"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := planRequirement(planControl, tc.assessment, tc.invalid, tc.configured)
			if p.Status != tc.status || p.Result != tc.result {
				t.Errorf("status %q result %q, want %q %q", p.Status, p.Result, tc.status, tc.result)
			}
			if !strings.Contains(p.Reason, tc.reasonContain) {
				t.Errorf("reason %q, want it to contain %q", p.Reason, tc.reasonContain)
			}
			if (p.Status == PlanRuns) != (p.Reason == "") {
				t.Errorf("status %s with reason %q: only a requirement that runs has none", p.Status, p.Reason)
			}
			if p.Control != "C01" || p.ControlTitle != "Encrypt data" || p.Requirement != "C01.TR01" {
				t.Errorf("identity = %+v", p)
			}
		})
	}
}

func TestPlanRequirement_StepNames(t *testing.T) {
	p := planRequirement(planControl, planAssessment([]string{"a"},
		gemara.NamedStep("first", step_Pass), nil, gemara.NamedStep("second", step_Fail)), "", []string{"a"})
	if !slices.Equal(p.Steps, []string{"first", "second"}) {
		t.Errorf("steps = %v; a nil step has no name", p.Steps)
	}
	unnamed := planRequirement(planControl, planAssessment([]string{"a"}, step_Pass), "", []string{"a"})
	if len(unnamed.Steps) != 1 || !strings.Contains(unnamed.Steps[0], "step_Pass") {
		t.Errorf("an unnamed step is listed by its function name: %v", unnamed.Steps)
	}
}

func TestAppliesTo(t *testing.T) {
	for _, tc := range []struct {
		requirement, configured []string
		want                    bool
	}{
		{[]string{"a"}, []string{"a"}, true},
		{[]string{"a", "b"}, []string{"c", "b"}, true},
		{[]string{"a"}, []string{"A"}, false},
		{[]string{"a"}, nil, false},
		{nil, []string{"a"}, false},
		{nil, nil, false},
	} {
		if got := appliesTo(tc.requirement, tc.configured); got != tc.want {
			t.Errorf("appliesTo(%v, %v) = %v", tc.requirement, tc.configured, got)
		}
	}
}
