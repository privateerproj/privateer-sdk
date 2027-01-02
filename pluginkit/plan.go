package pluginkit

import (
	"errors"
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
	// UnusedApplicability are the configured applicability values no
	// requirement of the catalogs the run would evaluate lists, such as a
	// mistyped one. The run logs them as a warning and carries on.
	UnusedApplicability []string `json:"unused-applicability,omitempty"`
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
	Control      string `json:"control"`
	ControlTitle string `json:"control-title,omitempty"`
	Requirement  string `json:"requirement"`
	// Text is the requirement's text in the catalog.
	Text          string   `json:"text,omitempty"`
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
	// Matches are the catalogs an ambiguous entry matched, or the ones a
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
	p.Steps = stepNames(assessment.Steps)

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
func (e *EvaluationSuite) planCatalog(requested string, applicability []string) CatalogPlan {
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
	texts := map[string]string{}
	for _, control := range e.catalog.Controls {
		for _, requirement := range control.AssessmentRequirements {
			texts[requirement.Id] = requirement.Text
		}
	}
	for _, evaluation := range evalLog.Evaluations {
		for _, assessment := range evaluation.AssessmentLogs {
			id := assessment.Requirement.EntryId
			plan := planRequirement(evaluation, assessment, e.invalid[assessment], applicability)
			plan.Text = texts[id]
			// In benchmark mode the evaluation log holds timing wrappers;
			// name the steps the plugin registered.
			plan.Steps = stepNames(e.steps[id])
			p.Requirements = append(p.Requirements, plan)
		}
	}
	return p
}

// stepNames returns the names of the steps, skipping nil ones.
func stepNames(steps []gemara.AssessmentStep) []string {
	var names []string
	for _, step := range steps {
		if step != nil {
			names = append(names, step.String())
		}
	}
	return names
}

// Plan works out what Mobilize would evaluate for the configured target,
// without running a loader, a step or a change. It reads the config, loads
// the declared catalogs, resolves imports and matches the requested
// catalogs as Mobilize does, and plans each requirement of every catalog
// the run would evaluate.
//
// When Mobilize would stop before evaluating anything, Plan returns the same
// error, and the plan holds what it found up to that point, with the error
// in Plan.Error. A configured applicability that matches no requirement of a
// requested catalog is such an error, but the plan still lists every
// requirement, so it shows what the catalog does apply to.
func (v *EvaluationOrchestrator) Plan() (Plan, error) {
	v.setupConfig()
	p := Plan{
		Plugin:        v.PluginName,
		PluginVersion: v.PluginVersion,
		Target:        v.config.ServiceName,
		Applicability: v.config.Policy.Applicability,
		Requested:     v.config.Policy.ControlCatalogs,
		Catalogs:      []CatalogPlan{},
	}
	fail := func(err error) (Plan, error) {
		p.Error = err.Error()
		return p, err
	}
	if v.config.Error != nil {
		return fail(BAD_CONFIG(v.config.Error, "mob10"))
	}
	if len(v.config.Policy.ControlCatalogs) == 0 {
		return fail(BAD_CONFIG(errors.New("no control catalogs configured"), "mob20"))
	}
	if err := v.loadDeclaredCatalogs(); err != nil {
		return fail(err)
	}
	for _, suite := range v.possibleSuites {
		v.resolveImports(suite)
	}
	if len(v.possibleSuites) == 0 {
		return fail(NO_EVALUATION_SUITES("mob50"))
	}

	resolved, available := v.resolveCatalogs()
	p.Available = available
	var planned []*EvaluationSuite
	var requestedBy []string
	for _, r := range resolved {
		if r.problem != "" {
			p.Skipped = append(p.Skipped, SkippedCatalog{Requested: r.requested, Reason: r.problem, Matches: r.matched})
			continue
		}
		planned = append(planned, r.suite)
		requestedBy = append(requestedBy, r.requested)
	}
	if err := ambiguousCatalogError(resolved); err != nil {
		return fail(err)
	}
	if len(planned) == 0 {
		return fail(NO_MATCHING_CATALOGS(v.config.Policy.ControlCatalogs, available, "mob60"))
	}

	for i, suite := range planned {
		// checkApplicability resolves these too, but stops at the first catalog
		// that matches nothing, and the plan lists every catalog.
		suite.applicability = resolveApplicability(suite, v.config.Policy.Applicability, usedApplicability(suite))
		p.Catalogs = append(p.Catalogs, suite.planCatalog(requestedBy[i], suite.applicability))
	}
	p.UnusedApplicability = unusedApplicability(planned, v.config.Policy.Applicability)
	// Mobilize stops on these before it runs a step; the plan still shows
	// the requirements, which say what the catalogs apply to.
	if err := v.checkApplicability(planned); err != nil {
		return fail(err)
	}
	if v.PluginName == "" || v.config.ServiceName == "" {
		return fail(EVALUATION_ORCHESTRATOR_NAMES_NOT_SET(v.config.ServiceName, v.PluginName, "mob40"))
	}
	return p, nil
}

// PlanStatuses are the statuses a requirement plan can have, in the order a
// plan lists them: what runs first, then why the rest do not.
var PlanStatuses = []string{PlanRuns, PlanNotApplicable, PlanNoSteps, PlanInvalid}

// Count returns how many of the catalog's requirements have the status.
func (c CatalogPlan) Count(status string) int {
	n := 0
	for _, r := range c.Requirements {
		if r.Status == status {
			n++
		}
	}
	return n
}

// Count returns how many requirements across the plan's catalogs have the
// status.
func (p Plan) Count(status string) int {
	n := 0
	for _, c := range p.Catalogs {
		n += c.Count(status)
	}
	return n
}

// unusedApplicability returns the configured values no requirement of the
// planned suites lists, by id or by group title, in configured order and once each, as
// checkApplicability warns about them. When no requirement lists any value,
// it returns none, since then every requirement is invalid instead.
func unusedApplicability(planned []*EvaluationSuite, configured []string) []string {
	matched := map[string]bool{}
	checked := false
	for _, suite := range planned {
		used := usedApplicability(suite)
		checked = checked || len(used) > 0
		for _, value := range configured {
			if slices.ContainsFunc(resolveApplicability(suite, []string{value}, used), func(id string) bool { return used[id] }) {
				matched[value] = true
			}
		}
	}
	if !checked {
		return nil
	}
	var unused []string
	for _, value := range configured {
		if !matched[value] && !slices.Contains(unused, value) {
			unused = append(unused, value)
		}
	}
	return unused
}
