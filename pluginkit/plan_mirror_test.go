package pluginkit

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/config"
)

// mirrorValues are the applicability values random catalogs and policies use.
var mirrorValues = []string{"a", "b", "c"}

// randomSubset picks each value with probability one half.
func randomSubset(r *rand.Rand, values []string) []string {
	var out []string
	for _, v := range values {
		if r.IntN(2) == 0 {
			out = append(out, v)
		}
	}
	return out
}

// mirrorOrchestrator builds, from a seed, an orchestrator over one or two
// random catalogs: controls with or without an objective, requirements with
// random applicability (sometimes none), and steps that are present, absent
// or nil, with a random configured applicability. The same seed builds the
// same orchestrator, so Plan and Mobilize can each get a fresh copy.
func mirrorOrchestrator(seed uint64) *EvaluationOrchestrator {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Policy.Applicability = randomSubset(r, mirrorValues)
	o := &EvaluationOrchestrator{PluginName: "mirror-plugin", config: cfg}
	pass := gemara.NamedStep("pass", step_Pass)
	fail := gemara.NamedStep("fail", step_Fail)
	for c := 0; c <= r.IntN(2); c++ {
		id := fmt.Sprintf("cat-%d", c)
		cat := &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: id}}
		steps := map[string][]gemara.AssessmentStep{}
		for i := 0; i < 1+r.IntN(4); i++ {
			control := gemara.Control{Id: fmt.Sprintf("C%02d", i), Title: fmt.Sprintf("Control %d", i)}
			if r.IntN(5) != 0 {
				control.Objective = "objective"
			}
			for j := 0; j < 1+r.IntN(3); j++ {
				reqID := fmt.Sprintf("%s.TR%02d", control.Id, j)
				req := gemara.AssessmentRequirement{Id: reqID, Text: "text"}
				if r.IntN(6) != 0 {
					req.Applicability = randomSubset(r, mirrorValues)
				}
				control.AssessmentRequirements = append(control.AssessmentRequirements, req)
				switch r.IntN(5) {
				case 0: // no steps
				case 1:
					steps[reqID] = []gemara.AssessmentStep{pass, nil}
				case 2:
					steps[reqID] = []gemara.AssessmentStep{fail}
				default:
					steps[reqID] = []gemara.AssessmentStep{pass}
				}
			}
			cat.Controls = append(cat.Controls, control)
		}
		// Sometimes import a control from a shared reference catalog, with
		// steps for its requirement, so imports go through the comparison too.
		if r.IntN(3) == 0 {
			cat.Imports = []gemara.MultiEntryMapping{{ReferenceId: "shared", Entries: []gemara.ArtifactMapping{{ReferenceId: "S01"}}}}
			if r.IntN(2) == 0 {
				steps["S01.TR01"] = []gemara.AssessmentStep{pass}
			}
		}
		if len(steps) == 0 {
			steps["unused"] = []gemara.AssessmentStep{pass}
		}
		cfg.Policy.ControlCatalogs = append(cfg.Policy.ControlCatalogs, id)
		o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: id, catalog: cat, source: cat, config: cfg, steps: steps})
	}
	o.referenceCatalogs = map[string]*gemara.ControlCatalog{"shared": {
		Metadata: gemara.Metadata{Id: "shared"},
		Controls: []gemara.Control{{Id: "S01", Title: "Shared", Objective: "shared", AssessmentRequirements: []gemara.AssessmentRequirement{
			{Id: "S01.TR01", Text: "shared", Applicability: randomSubset(r, mirrorValues)},
		}}},
	}}
	o.AddLoader(func(c *config.Config) (any, error) { return c, nil })
	return o
}

// TestPlan_MatchesMobilize plans and runs the same random orchestrators and
// checks every prediction against what the run did: a requirement the plan
// says runs had its steps run, and any other got the predicted result with
// no step run, and the reason as its message where the SDK sets one. Where
// the plan says the run stops, Mobilize stops with the same error.
func TestPlan_MatchesMobilize(t *testing.T) {
	var ran, notApplicable, noSteps, invalid, stopped, imported int
	for seed := uint64(0); seed < 300; seed++ {
		plan, planErr := mirrorOrchestrator(seed).Plan()
		run := mirrorOrchestrator(seed)
		runErr := run.Mobilize()

		if planErr != nil || runErr != nil {
			stopped++
			if planErr == nil || runErr == nil || planErr.Error() != runErr.Error() {
				t.Errorf("seed %d: Plan error %v, Mobilize error %v", seed, planErr, runErr)
			}
			continue
		}

		actual := map[string]*gemara.AssessmentLog{}
		for _, suite := range run.Evaluation_Suites {
			for _, evaluation := range suite.EvaluationLog.Evaluations {
				for _, log := range evaluation.AssessmentLogs {
					actual[suite.CatalogId+"/"+log.Requirement.EntryId] = log
				}
			}
		}
		planned := 0
		for _, catalog := range plan.Catalogs {
			if catalog.Error != "" {
				t.Errorf("seed %d: catalog %s error %s", seed, catalog.Catalog, catalog.Error)
				continue
			}
			for _, req := range catalog.Requirements {
				planned++
				if req.Control == "S01" {
					imported++
				}
				key := catalog.Catalog + "/" + req.Requirement
				log, ok := actual[key]
				if !ok {
					t.Errorf("seed %d: the plan lists %s, the run has no result for it", seed, key)
					continue
				}
				switch req.Status {
				case PlanRuns:
					ran++
					if log.StepsExecuted == 0 {
						t.Errorf("seed %d: %s planned to run, but no step ran (result %v: %s)", seed, key, log.Result, log.Message)
					}
				default:
					switch req.Status {
					case PlanNotApplicable:
						notApplicable++
					case PlanNoSteps:
						noSteps++
					case PlanInvalid:
						invalid++
						if log.Message != req.Reason {
							t.Errorf("seed %d: %s message %q, plan reason %q", seed, key, log.Message, req.Reason)
						}
					}
					if log.StepsExecuted != 0 || log.Result.String() != req.Result {
						t.Errorf("seed %d: %s planned %s (%s), the run got %v with %d steps run: %s",
							seed, key, req.Status, req.Result, log.Result, log.StepsExecuted, log.Message)
					}
				}
			}
		}
		if planned != len(actual) {
			t.Errorf("seed %d: the plan lists %d requirements, the run evaluated %d", seed, planned, len(actual))
		}
	}
	// Every kind of prediction must be exercised, or the test proves little.
	t.Logf("checked: %d run, %d not applicable, %d no steps, %d invalid; %d seeds stopped before running", ran, notApplicable, noSteps, invalid, stopped)
	t.Logf("%d planned requirements came from an imported control", imported)
	for name, n := range map[string]int{"runs": ran, "not applicable": notApplicable, "no steps": noSteps, "invalid": invalid, "stopped": stopped, "imported": imported} {
		if n == 0 {
			t.Errorf("no seed produced a %q case", name)
		}
	}
}
