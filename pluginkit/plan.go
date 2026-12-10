package pluginkit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gemaraproj/go-gemara"
)

// A Plan is what a run of the plugin would evaluate for the configured
// target, worked out without running it: which catalogs it would evaluate,
// and for each requirement whether its steps would run or what result it
// would get without them. Plan builds it from the same config, catalogs and
// checks as Mobilize, but runs no loader, no step and no change.
type Plan struct {
	Plugin        string `json:"plugin"`
	PluginVersion string `json:"plugin-version,omitempty"`
	// Target is the service the plan is for.
	Target        string   `json:"target"`
	Applicability []string `json:"applicability"`
	// Requested is the policy's catalogs, as configured.
	Requested []string `json:"requested-catalogs"`
	// Available is every catalog the plugin offers.
	Available []string `json:"available-catalogs"`
	// Catalogs are the catalogs the run would evaluate, in order.
	Catalogs []CatalogPlan `json:"catalogs"`
	// Skipped are the requested catalogs the run would not evaluate.
	Skipped []SkippedCatalog `json:"skipped-catalogs,omitempty"`
	// Error is why the run would stop before evaluating anything, if it
	// would.
	Error string `json:"error,omitempty"`
}

// CatalogPlan is one catalog the run would evaluate.
type CatalogPlan struct {
	Catalog string `json:"catalog"`
	// Requested is the policy.catalogs entry that selected it.
	Requested    string            `json:"requested"`
	Requirements []RequirementPlan `json:"requirements"`
	// Error is why the catalog would not be evaluated though it was
	// selected, such as a catalog with no requirements.
	Error string `json:"error,omitempty"`
}

// RequirementPlan is what the run would do with one requirement.
type RequirementPlan struct {
	Control       string   `json:"control"`
	ControlTitle  string   `json:"control-title,omitempty"`
	Requirement   string   `json:"requirement"`
	Applicability []string `json:"applicability"`
	// Status is one of the Plan* statuses.
	Status string `json:"status"`
	// Result is the result the requirement would get without its steps
	// running; empty when its steps run and decide it.
	Result string `json:"result,omitempty"`
	// Reason says why the steps would not run, when they would not.
	Reason string `json:"reason,omitempty"`
	// Steps are the names of the requirement's steps, in order.
	Steps []string `json:"steps,omitempty"`
}

// What a run would do with a requirement.
const (
	// PlanRuns: the requirement applies and has steps; they decide the result.
	PlanRuns = "runs"
	// PlanNotApplicable: the requirement applies to none of the configured
	// applicability values, so it is Not Applicable and no step runs.
	PlanNotApplicable = "not-applicable"
	// PlanNoSteps: the requirement applies but the plugin has no steps for
	// it, so it is Unknown.
	PlanNoSteps = "no-steps"
	// PlanInvalid: the catalog entry cannot be judged, so the requirement
	// is Failed whatever it applies to.
	PlanInvalid = "invalid"
)

// SkippedCatalog is a requested catalog the run would not evaluate, and why.
type SkippedCatalog struct {
	Requested string `json:"requested"`
	// Reason is "not found", "ambiguous" or "duplicate".
	Reason string `json:"reason"`
	// Matches are the catalogs an ambiguous entry matched, or the one a
	// duplicate entry repeats.
	Matches []string `json:"matches,omitempty"`
}

// planRequirement predicts what a run does with one assessment, in the order
// the run decides it. An invalid catalog entry is Failed whatever else holds
// (EvaluationSuite.failInvalid). Otherwise gemara's ControlEvaluation.Evaluate
// marks a requirement that applies to none of the configured values Not
// Applicable without running it, and AssessmentLog.Run's precheck makes an
// applicable one with no steps, or a nil step, Unknown. Every other
// requirement runs its steps.
func planRequirement(control *gemara.ControlEvaluation, assessment *gemara.AssessmentLog, invalidReason string, configured []string) RequirementPlan {
	p := RequirementPlan{
		Control:       control.Control.EntryId,
		ControlTitle:  control.Name,
		Requirement:   assessment.Requirement.EntryId,
		Applicability: assessment.Applicability,
	}
	for _, step := range assessment.Steps {
		if step != nil {
			p.Steps = append(p.Steps, step.String())
		}
	}

	switch {
	case invalidReason != "":
		p.Status, p.Result, p.Reason = PlanInvalid, gemara.Failed.String(), invalidReason
	case !appliesTo(assessment.Applicability, configured):
		p.Status, p.Result = PlanNotApplicable, gemara.NotApplicable.String()
		p.Reason = fmt.Sprintf("applies to %s; the run requests %s", listOrNone(assessment.Applicability), listOrNone(configured))
	case len(assessment.Steps) == 0:
		p.Status, p.Result, p.Reason = PlanNoSteps, gemara.Unknown.String(), "the plugin has no steps for this requirement"
	case slices.ContainsFunc(assessment.Steps, func(step gemara.AssessmentStep) bool { return step == nil }):
		p.Status, p.Result, p.Reason = PlanNoSteps, gemara.Unknown.String(), "one of the plugin's steps for this requirement is nil"
	default:
		p.Status = PlanRuns
	}
	return p
}

// appliesTo reports whether a requirement with these applicability values
// applies to a run configured with these, as ControlEvaluation.Evaluate
// decides it: when they share a value.
func appliesTo(requirement, configured []string) bool {
	return slices.ContainsFunc(requirement, func(value string) bool { return slices.Contains(configured, value) })
}

// listOrNone formats a list of values for a reason, or says it is empty.
func listOrNone(values []string) string {
	if len(values) == 0 {
		return "nothing"
	}
	return strings.Join(values, ", ")
}

// planCatalog plans one suite the run would evaluate. It makes the checks
// EvaluationSuite.Evaluate makes before running a step, in the same order,
// and reports the first that fails as the catalog's error; otherwise it
// plans each requirement of the evaluation log Evaluate would build.
func (e *EvaluationSuite) planCatalog(requested string, configured []string) CatalogPlan {
	p := CatalogPlan{Catalog: e.CatalogId, Requested: requested, Requirements: []RequirementPlan{}}
	if _, err := e.GetAssessmentRequirements(); err != nil {
		p.Error = BAD_ASSESSMENT_REQS(err, "ev20").Error()
		return p
	}
	evalLog, err := e.setupEvalLog(e.steps)
	if err != nil {
		p.Error = BAD_EVAL_LOG(err, "ev30").Error()
		return p
	}
	if len(evalLog.Evaluations) == 0 {
		p.Error = EVAL_SUITE_CRASHED("ev40").Error()
		return p
	}
	for _, evaluation := range evalLog.Evaluations {
		for _, assessment := range evaluation.AssessmentLogs {
			p.Requirements = append(p.Requirements, planRequirement(evaluation, assessment, e.invalid[assessment.Requirement.EntryId], configured))
		}
	}
	return p
}
