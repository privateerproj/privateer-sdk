package pluginkit

import (
	"slices"
	"testing"

	"github.com/gemaraproj/go-gemara"
)

// importingOrchestrator offers catalog primary, with control P-1, which
// imports control I-1 (but not I-2) from catalog imported. P-1 and I-1 have
// steps; the configured applicability is "a".
func importingOrchestrator() *EvaluationOrchestrator {
	req := func(id string, applicability ...string) []gemara.AssessmentRequirement {
		return []gemara.AssessmentRequirement{{Id: id, Text: "text", Applicability: applicability}}
	}
	primary := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "primary"},
		Controls: []gemara.Control{{Id: "P-1", Title: "Own", Objective: "own", AssessmentRequirements: req("P-1.T01", "a")}},
		Imports:  []gemara.MultiEntryMapping{{ReferenceId: "imported", Entries: []gemara.ArtifactMapping{{ReferenceId: "I-1"}}}},
	}
	imported := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "imported"},
		Controls: []gemara.Control{
			{Id: "I-1", Title: "Imported", Objective: "imported", AssessmentRequirements: req("I-1.T01", "a")},
			{Id: "I-2", Title: "Not imported", Objective: "other", AssessmentRequirements: req("I-2.T01", "a")},
		},
	}
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Policy.ControlCatalogs = []string{"primary"}
	cfg.Policy.Applicability = []string{"a"}
	o := &EvaluationOrchestrator{PluginName: "importer", config: cfg,
		referenceCatalogs: map[string]*gemara.ControlCatalog{"primary": primary, "imported": imported}}
	if err := o.AddEvaluationSuite("primary", nil, map[string][]gemara.AssessmentStep{
		"P-1.T01": {gemara.NamedStep("own", step_Pass)},
		"I-1.T01": {gemara.NamedStep("imported", step_Fail)},
	}); err != nil {
		panic(err)
	}
	for _, suite := range o.possibleSuites {
		suite.config = cfg
	}
	return o
}

// A plan includes the requirements of imported controls, and only the
// imported ones, as the run evaluates them.
func TestPlan_ImportedControls(t *testing.T) {
	p, err := importingOrchestrator().Plan()
	if err != nil {
		t.Fatal(err)
	}
	var planned []string
	for _, r := range p.Catalogs[0].Requirements {
		planned = append(planned, r.Control+"/"+r.Requirement+":"+r.Status+":"+r.ControlTitle)
	}
	want := []string{"P-1/P-1.T01:runs:Own", "I-1/I-1.T01:runs:Imported"}
	if !slices.Equal(planned, want) {
		t.Errorf("planned = %v, want %v", planned, want)
	}

	run := importingOrchestrator()
	if err := run.Mobilize(); err != nil {
		t.Fatal(err)
	}
	var evaluated []string
	for _, evaluation := range run.Evaluation_Suites[0].EvaluationLog.Evaluations {
		for _, log := range evaluation.AssessmentLogs {
			if log.StepsExecuted > 0 {
				evaluated = append(evaluated, evaluation.Control.EntryId+"/"+log.Requirement.EntryId)
			}
		}
	}
	if want := []string{"P-1/P-1.T01", "I-1/I-1.T01"}; !slices.Equal(evaluated, want) {
		t.Errorf("the run ran %v, the plan said %v", evaluated, want)
	}
}

// Planning resolves imports from the registered catalog each time, so a
// second plan is the same as the first.
func TestPlan_Repeatable(t *testing.T) {
	o := importingOrchestrator()
	first, err1 := o.Plan()
	second, err2 := o.Plan()
	if err1 != nil || err2 != nil || len(first.Catalogs[0].Requirements) != len(second.Catalogs[0].Requirements) {
		t.Errorf("plans differ: %+v\n%+v", first, second)
	}
}

// Planning first does not change what a run then does.
func TestPlan_ThenMobilize(t *testing.T) {
	planned := importingOrchestrator()
	if _, err := planned.Plan(); err != nil {
		t.Fatal(err)
	}
	if err := planned.Mobilize(); err != nil {
		t.Fatal(err)
	}
	alone := importingOrchestrator()
	if err := alone.Mobilize(); err != nil {
		t.Fatal(err)
	}
	results := func(o *EvaluationOrchestrator) []string {
		var out []string
		for _, evaluation := range o.Evaluation_Suites[0].EvaluationLog.Evaluations {
			for _, log := range evaluation.AssessmentLogs {
				out = append(out, log.Requirement.EntryId+":"+log.Result.String())
			}
		}
		return out
	}
	if a, b := results(planned), results(alone); !slices.Equal(a, b) {
		t.Errorf("after a plan the run got %v, without one %v", a, b)
	}
}
