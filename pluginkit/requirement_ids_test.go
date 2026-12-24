package pluginkit

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/shared"
)

// reqIdControl returns a control with one assessment requirement per id.
func reqIdControl(controlId string, requirementIds ...string) gemara.Control {
	control := gemara.Control{Id: controlId, Title: controlId, Objective: "objective of " + controlId}
	for _, id := range requirementIds {
		control.AssessmentRequirements = append(control.AssessmentRequirements, gemara.AssessmentRequirement{
			Id:            id,
			Text:          "text of " + id,
			Applicability: requestedApplicability,
		})
	}
	return control
}

func TestMobilize_SharedRequirementIDKeepsPerControlMetadata(t *testing.T) {
	const id = "SHARED.01"
	for _, tc := range []struct {
		name     string
		imported bool
	}{
		{name: "local controls"},
		{name: "imported control", imported: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			valid := reqIdControl("valid", id)
			valid.AssessmentRequirements[0].Recommendation = "repair the valid control"
			invalid := reqIdControl("invalid", id)
			invalid.Objective = ""
			invalid.AssessmentRequirements[0].Applicability = []string{"tlp-red"}
			invalid.AssessmentRequirements[0].Recommendation = "repair the invalid catalog entry"
			catalog := reqIdCatalog("main", valid, invalid)
			refs := map[string]*gemara.ControlCatalog{"main": catalog}
			if tc.imported {
				catalog.Controls = []gemara.Control{valid}
				catalog.Imports = []gemara.MultiEntryMapping{{
					ReferenceId: "source", Entries: []gemara.ArtifactMapping{{ReferenceId: invalid.Id}},
				}}
				refs["source"] = reqIdCatalog("source", invalid)
			}

			cfg := setBasicConfig()
			cfg.Write = false
			cfg.Policy.ControlCatalogs = []string{"main"}
			o := &EvaluationOrchestrator{PluginName: "test-plugin", config: cfg, referenceCatalogs: refs}
			if err := o.AddEvaluationSuite("main", nil, map[string][]gemara.AssessmentStep{id: {step_Pass}}); err != nil {
				t.Fatal(err)
			}
			if err := o.Mobilize(); err != nil {
				t.Fatal(err)
			}
			if got := ExitCodeFor(o, nil); got != shared.TestFail {
				t.Errorf("exit code = %d, want %d", got, shared.TestFail)
			}
			evaluations := o.Evaluation_Suites[0].EvaluationLog.Evaluations
			if len(evaluations) != 2 {
				t.Fatalf("expected 2 controls, got %+v", evaluations)
			}
			passed, failed := evaluations[0].AssessmentLogs[0], evaluations[1].AssessmentLogs[0]
			if passed.Result != gemara.Passed || evaluations[0].Result != gemara.Passed || passed.StepsExecuted != 1 {
				t.Errorf("expected the valid control to pass one step, got %+v", passed)
			}
			if passed.Recommendation != valid.AssessmentRequirements[0].Recommendation {
				t.Errorf("valid control recommendation = %q", passed.Recommendation)
			}
			if failed.Result != gemara.Failed || evaluations[1].Result != gemara.Failed || failed.StepsExecuted != 0 ||
				!strings.Contains(failed.Message, `control "invalid"`) {
				t.Errorf("expected only the invalid control to fail before running, got %+v", failed)
			}
			if failed.Recommendation != invalid.AssessmentRequirements[0].Recommendation {
				t.Errorf("invalid control recommendation = %q", failed.Recommendation)
			}
			if _, err := time.Parse(time.RFC3339, string(failed.Start)); err != nil {
				t.Errorf("expected a timestamp for the catalog check that failed the assessment: %v", err)
			}
		})
	}
}

func TestEvaluate_UnrunControlKeepsItsRecommendation(t *testing.T) {
	const id = "SHARED.01"
	first, second := reqIdControl("first", id), reqIdControl("second", id)
	second.AssessmentRequirements[0].Recommendation = "remediate the second control"
	var calls int
	step := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		calls++
		return gemara.Passed, "ok", gemara.High
	}
	suite := &EvaluationSuite{
		CatalogId: "main", catalog: reqIdCatalog("main", first, second), config: setBasicConfig(),
		steps:         map[string][]gemara.AssessmentStep{id: {step}},
		stopRequested: func() bool { return calls > 0 },
	}
	if err := suite.Evaluate("test-service"); err != nil {
		t.Fatal(err)
	}
	unrun := suite.EvaluationLog.Evaluations[1].AssessmentLogs[0]
	if unrun.Result != gemara.NotRun || calls != 1 || unrun.Start != "" {
		t.Errorf("expected the second assessment to remain unrun, got %+v (calls=%d)", unrun, calls)
	}
	if unrun.Recommendation != second.AssessmentRequirements[0].Recommendation {
		t.Errorf("unrun control recommendation = %q", unrun.Recommendation)
	}
}

func reqIdCatalog(catalogId string, controls ...gemara.Control) *gemara.ControlCatalog {
	return &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: catalogId}, Controls: controls}
}

func TestRequirementIdConflicts(t *testing.T) {
	tests := []struct {
		name    string
		catalog *gemara.ControlCatalog
		want    []requirementIdConflict
	}{
		{
			name:    "unique ids",
			catalog: reqIdCatalog("cat", reqIdControl("C-01", "C-01.01", "C-01.02"), reqIdControl("C-02", "C-02.01")),
		},
		{
			name:    "same id under two controls",
			catalog: reqIdCatalog("cat", reqIdControl("REPRO-01", "REQ.01"), reqIdControl("REPRO-02", "REQ.01")),
			want:    []requirementIdConflict{{Id: "REQ.01", First: "REPRO-01", Second: "REPRO-02"}},
		},
		{
			name:    "every repeat is reported, in catalog order",
			catalog: reqIdCatalog("cat", reqIdControl("A", "X", "Y"), reqIdControl("B", "Y"), reqIdControl("C", "X", "Y")),
			want: []requirementIdConflict{
				{Id: "Y", First: "A", Second: "B"},
				{Id: "X", First: "A", Second: "C"},
				{Id: "Y", First: "A", Second: "C"},
			},
		},
		{
			name:    "a control repeating the id twice is reported once",
			catalog: reqIdCatalog("cat", reqIdControl("A", "X"), reqIdControl("B", "X", "X")),
			want:    []requirementIdConflict{{Id: "X", First: "A", Second: "B"}},
		},
		{
			name:    "same id twice under one control is left to the schema",
			catalog: reqIdCatalog("cat", reqIdControl("C-01", "C-01.01", "C-01.01")),
		},
		{
			name:    "control without requirements",
			catalog: reqIdCatalog("cat", reqIdControl("C-01"), reqIdControl("C-02", "C-02.01")),
		},
		{
			name: "nil catalog",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := requirementIdConflicts(tt.catalog); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("requirementIdConflicts() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestMobilize_RequirementIdAcrossControls runs whole catalogs through Mobilize
// with a step that counts its calls, and captures the log.
func TestMobilize_RequirementIdAcrossControls(t *testing.T) {
	type result struct {
		steps int
		code  int
		err   error
		log   string
	}
	mobilize := func(t *testing.T, reference map[string]*gemara.ControlCatalog, catalogs ...*gemara.ControlCatalog) result {
		t.Helper()
		var r result
		var out bytes.Buffer
		counting := func(_ interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
			r.steps++
			return gemara.Passed, "counted", gemara.High
		}
		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: &out, Level: hclog.Warn})
		cfg.Policy.ControlCatalogs = nil
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, referenceCatalogs: reference}
		for _, catalog := range catalogs {
			cfg.Policy.ControlCatalogs = append(cfg.Policy.ControlCatalogs, catalog.Metadata.Id)
			steps := map[string][]gemara.AssessmentStep{}
			for _, control := range catalog.Controls {
				for _, requirement := range control.AssessmentRequirements {
					steps[requirement.Id] = []gemara.AssessmentStep{counting}
				}
			}
			o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: catalog.Metadata.Id, catalog: catalog, source: catalog, steps: steps, config: cfg})
		}
		r.err = o.Mobilize()
		r.code = ExitCodeFor(o, r.err)
		r.log = out.String()
		return r
	}
	const warning = "requirement id is used by more than one control"
	runs := func(t *testing.T, r result, steps int) {
		t.Helper()
		if r.err != nil || r.code != shared.TestPass || r.steps != steps {
			t.Errorf("got err=%v code=%d steps=%d, want nil, TestPass, %d", r.err, r.code, r.steps, steps)
		}
	}
	warns := func(t *testing.T, r result, wants ...string) {
		t.Helper()
		if strings.Count(r.log, warning) != 1 {
			t.Fatalf("want one warning, got log %q", r.log)
		}
		for _, want := range wants {
			if !strings.Contains(r.log, want) {
				t.Errorf("warning %q does not contain %s", r.log, want)
			}
		}
	}

	t.Run("unique ids run without a warning", func(t *testing.T) {
		r := mobilize(t, nil, reqIdCatalog("cat", reqIdControl("C-01", "C-01.01"), reqIdControl("C-02", "C-02.01")))
		runs(t, r, 2)
		if strings.Contains(r.log, warning) {
			t.Errorf("unexpected warning: %q", r.log)
		}
	})

	t.Run("same id under two controls warns and runs", func(t *testing.T) {
		r := mobilize(t, nil, reqIdCatalog("repro.cat", reqIdControl("REPRO-01", "REQ.01"), reqIdControl("REPRO-02", "REQ.01")))
		runs(t, r, 2)
		warns(t, r, "catalog=repro.cat", "requirement=REQ.01", `controls=["REPRO-01", "REPRO-02"]`)
	})

	// Each catalog is its own suite with its own controls, so an id repeated
	// across catalogs reaches each control once. Catalogs that import controls
	// repeat ids this way by design.
	t.Run("same id in two catalogs runs without a warning", func(t *testing.T) {
		r := mobilize(t, nil,
			reqIdCatalog("cat-a", reqIdControl("A-01", "SHARED.01")),
			reqIdCatalog("cat-b", reqIdControl("B-01", "SHARED.01")),
		)
		runs(t, r, 2)
		if strings.Contains(r.log, warning) {
			t.Errorf("unexpected warning: %q", r.log)
		}
	})

	t.Run("imported control that reuses an id warns and runs", func(t *testing.T) {
		library := reqIdCatalog("library", reqIdControl("LIB-01", "REQ.01"))
		catalog := reqIdCatalog("cat", reqIdControl("OWN-01", "REQ.01"))
		catalog.Imports = []gemara.MultiEntryMapping{{
			ReferenceId: "library",
			Entries:     []gemara.ArtifactMapping{{ReferenceId: "LIB-01"}},
		}}
		r := mobilize(t, map[string]*gemara.ControlCatalog{"library": library}, catalog)
		runs(t, r, 2)
		warns(t, r, "requirement=REQ.01", `controls=["OWN-01", "LIB-01"]`)
	})
}
