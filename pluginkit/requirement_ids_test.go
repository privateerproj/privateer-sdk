package pluginkit

import (
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"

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

func reqIdCatalog(catalogId string, controls ...gemara.Control) *gemara.ControlCatalog {
	return &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: catalogId}, Controls: controls}
}

func TestCheckRequirementIds(t *testing.T) {
	tests := []struct {
		name    string
		catalog *gemara.ControlCatalog
		wantErr []string // substrings the error must contain; nil means no error
	}{
		{
			name:    "unique ids",
			catalog: reqIdCatalog("cat", reqIdControl("C-01", "C-01.01", "C-01.02"), reqIdControl("C-02", "C-02.01")),
		},
		{
			name:    "same id under two controls",
			catalog: reqIdCatalog("cat", reqIdControl("REPRO-01", "REQ.01"), reqIdControl("REPRO-02", "REQ.01")),
			wantErr: []string{`"REQ.01"`, `"REPRO-01"`, `"REPRO-02"`},
		},
		{
			name:    "first repeat is reported",
			catalog: reqIdCatalog("cat", reqIdControl("A", "X", "Y"), reqIdControl("B", "Y"), reqIdControl("C", "X")),
			wantErr: []string{`"Y"`, `"A"`, `"B"`},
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
			err := checkRequirementIds(tt.catalog)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error, got nil")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}
		})
	}
}

// TestMobilize_RequirementIdAcrossControls runs whole catalogs through Mobilize
// with a step that counts its calls, so it shows both the exit code and
// whether any step ran before the check.
func TestMobilize_RequirementIdAcrossControls(t *testing.T) {
	type result struct {
		steps int
		code  int
		err   error
	}
	mobilize := func(t *testing.T, reference map[string]*gemara.ControlCatalog, catalogs ...*gemara.ControlCatalog) result {
		t.Helper()
		var r result
		counting := func(_ interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
			r.steps++
			return gemara.Passed, "counted", gemara.High
		}
		cfg := setBasicConfig()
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
		return r
	}
	failsBeforeAnyStep := func(t *testing.T, r result, wants ...string) {
		t.Helper()
		if r.err == nil {
			t.Fatal("expected an error, got nil")
		}
		for _, want := range wants {
			if !strings.Contains(r.err.Error(), want) {
				t.Errorf("error %q does not contain %s", r.err, want)
			}
		}
		if r.code != shared.BadUsage {
			t.Errorf("exit code = %d, want BadUsage (%d)", r.code, shared.BadUsage)
		}
		if r.steps != 0 {
			t.Errorf("%d steps ran before the check", r.steps)
		}
	}

	t.Run("unique ids run", func(t *testing.T) {
		r := mobilize(t, nil, reqIdCatalog("cat", reqIdControl("C-01", "C-01.01"), reqIdControl("C-02", "C-02.01")))
		if r.err != nil || r.code != shared.TestPass || r.steps != 2 {
			t.Errorf("got err=%v code=%d steps=%d, want nil, TestPass, 2", r.err, r.code, r.steps)
		}
	})

	t.Run("same id under two controls fails with BadUsage", func(t *testing.T) {
		r := mobilize(t, nil, reqIdCatalog("repro.cat", reqIdControl("REPRO-01", "REQ.01"), reqIdControl("REPRO-02", "REQ.01")))
		failsBeforeAnyStep(t, r, "repro.cat", `"REQ.01"`, `"REPRO-01"`, `"REPRO-02"`)
	})

	// Each catalog is its own suite with its own controls, so an id repeated
	// across catalogs reaches each control once. Catalogs that import controls
	// repeat ids this way by design.
	t.Run("same id in two catalogs runs", func(t *testing.T) {
		r := mobilize(t, nil,
			reqIdCatalog("cat-a", reqIdControl("A-01", "SHARED.01")),
			reqIdCatalog("cat-b", reqIdControl("B-01", "SHARED.01")),
		)
		if r.err != nil || r.code != shared.TestPass || r.steps != 2 {
			t.Errorf("got err=%v code=%d steps=%d, want nil, TestPass, 2", r.err, r.code, r.steps)
		}
	})

	t.Run("imported control that reuses an id fails", func(t *testing.T) {
		library := reqIdCatalog("library", reqIdControl("LIB-01", "REQ.01"))
		catalog := reqIdCatalog("cat", reqIdControl("OWN-01", "REQ.01"))
		catalog.Imports = []gemara.MultiEntryMapping{{
			ReferenceId: "library",
			Entries:     []gemara.ArtifactMapping{{ReferenceId: "LIB-01"}},
		}}
		r := mobilize(t, map[string]*gemara.ControlCatalog{"library": library}, catalog)
		failsBeforeAnyStep(t, r, `"REQ.01"`, `"OWN-01"`, `"LIB-01"`)
	})
}
