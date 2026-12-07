package pluginkit

import (
	"errors"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

// groupedCatalog returns a catalog that declares the given applicability groups.
func groupedCatalog(id string, groups ...string) *gemara.ControlCatalog {
	catalog := getTestCatalogWithID(id)
	catalog.Metadata.ApplicabilityGroups = nil
	for _, group := range groups {
		catalog.Metadata.ApplicabilityGroups = append(catalog.Metadata.ApplicabilityGroups, gemara.Group{Id: group, Title: group})
	}
	return catalog
}

func orchestratorWith(applicability []string, catalogs ...*gemara.ControlCatalog) *EvaluationOrchestrator {
	cfg := &config.Config{Policy: config.Policy{Applicability: applicability}}
	o := &EvaluationOrchestrator{config: cfg}
	for _, catalog := range catalogs {
		o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: catalog.Metadata.Id, catalog: catalog, source: catalog})
	}
	return o
}

func TestCheckApplicability(t *testing.T) {
	tests := []struct {
		name          string
		applicability []string
		catalogs      []*gemara.ControlCatalog
		wantUnknown   string // substring naming the bad value; empty means no error
		wantValid     string // substring listing the valid values
	}{
		{
			name:          "all values declared",
			applicability: []string{"maturity-1", "maturity-2"},
			catalogs:      []*gemara.ControlCatalog{groupedCatalog("cat-a", "maturity-1", "maturity-2", "maturity-3")},
		},
		{
			name:          "one unknown value",
			applicability: []string{"maturity-1", "maturity-4"},
			catalogs:      []*gemara.ControlCatalog{groupedCatalog("cat-a", "maturity-1", "maturity-2", "maturity-3")},
			wantUnknown:   `["maturity-4"]`,
			wantValid:     `["maturity-1" "maturity-2" "maturity-3"]`,
		},
		{
			name:          "a title is not an id",
			applicability: []string{"Maturity Level 1"},
			catalogs:      []*gemara.ControlCatalog{groupedCatalog("cat-a", "maturity-1")},
			wantUnknown:   `["Maturity Level 1"]`,
			wantValid:     `["maturity-1"]`,
		},
		{
			name:          "value declared by only one of several catalogs",
			applicability: []string{"tlp-green"},
			catalogs: []*gemara.ControlCatalog{
				groupedCatalog("cat-a", "maturity-1"),
				groupedCatalog("cat-b", "tlp-green", "tlp-amber"),
			},
		},
		{
			name:          "unknown value names the union of declared groups",
			applicability: []string{"nope"},
			catalogs: []*gemara.ControlCatalog{
				groupedCatalog("cat-a", "maturity-1"),
				groupedCatalog("cat-b", "tlp-green"),
			},
			wantUnknown: `["nope"]`,
			wantValid:   `["maturity-1" "tlp-green"]`,
		},
		{
			name:          "repeated unknown value is reported once",
			applicability: []string{"nope", "nope"},
			catalogs:      []*gemara.ControlCatalog{groupedCatalog("cat-a", "maturity-1")},
			wantUnknown:   `["nope"]`,
		},
		{
			name:          "no catalog declares groups: nothing to check against, so skipped",
			applicability: []string{"anything"},
			catalogs:      []*gemara.ControlCatalog{groupedCatalog("cat-a"), groupedCatalog("cat-b")},
		},
		{
			name:          "one catalog without groups does not hide the other's groups",
			applicability: []string{"nope"},
			catalogs:      []*gemara.ControlCatalog{groupedCatalog("cat-a"), groupedCatalog("cat-b", "maturity-1")},
			wantUnknown:   `["nope"]`,
			wantValid:     `["maturity-1"]`,
		},
		{
			name:          "no suites registered",
			applicability: []string{"maturity-1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := orchestratorWith(tt.applicability, tt.catalogs...).checkApplicability()
			if tt.wantUnknown == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected an error")
			}
			if !errors.Is(err, ErrDevBug) {
				t.Errorf("error does not wrap ErrDevBug, so it would not map to BadUsage: %v", err)
			}
			if !strings.Contains(err.Error(), tt.wantUnknown) {
				t.Errorf("error %q does not name the bad value %s", err, tt.wantUnknown)
			}
			if tt.wantValid != "" && !strings.Contains(err.Error(), tt.wantValid) {
				t.Errorf("error %q does not list the valid values %s", err, tt.wantValid)
			}
			if got := ExitCodeFor(nil, err); got != shared.BadUsage {
				t.Errorf("exit code = %d, want BadUsage (%d)", got, shared.BadUsage)
			}
		})
	}
}

// TestMobilize_UnknownApplicabilityFailsBeforeAnyStepRuns is the shape of the
// bug: a catalog declares maturity-level-1, the config asks for maturity-1,
// and the run used to exit TestPass with no step executed.
func TestMobilize_UnknownApplicabilityFailsBeforeAnyStepRuns(t *testing.T) {
	run := func(t *testing.T, applicability string) (steps, code int, err error) {
		t.Helper()
		catalog := getTestCatalogWithRequirements()
		catalog.Metadata.ApplicabilityGroups = []gemara.Group{{Id: "maturity-level-1", Title: "Maturity Level 1"}}
		for ci := range catalog.Controls {
			for ri := range catalog.Controls[ci].AssessmentRequirements {
				catalog.Controls[ci].AssessmentRequirements[ri].Applicability = []string{"maturity-level-1"}
			}
		}
		cfg := setBasicConfig()
		cfg.Policy.ControlCatalogs = []string{"CCC.ObjStor"}
		cfg.Policy.Applicability = []string{applicability}
		counting := func(_ interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
			steps++
			return gemara.Failed, "counted", gemara.High
		}
		stepMap := map[string][]gemara.AssessmentStep{}
		ids, _ := getAllRequirementIds()
		for _, id := range ids {
			stepMap[id] = []gemara.AssessmentStep{counting}
		}
		o := &EvaluationOrchestrator{
			ServiceName: "test-service",
			PluginName:  "test-plugin",
			config:      cfg,
			possibleSuites: []*EvaluationSuite{
				{CatalogId: "CCC.ObjStor", catalog: catalog, source: catalog, steps: stepMap, config: cfg},
			},
		}
		err = o.Mobilize()
		return steps, ExitCodeFor(o, err), err
	}

	t.Run("typo fails with BadUsage and runs nothing", func(t *testing.T) {
		steps, code, err := run(t, "maturity-1")
		if err == nil || !strings.Contains(err.Error(), "maturity-1") || !strings.Contains(err.Error(), "maturity-level-1") {
			t.Fatalf("want an error naming the bad and the valid value, got %v", err)
		}
		if code != shared.BadUsage {
			t.Errorf("exit code = %d, want BadUsage (%d)", code, shared.BadUsage)
		}
		if steps != 0 {
			t.Errorf("%d steps ran before the check", steps)
		}
	})

	t.Run("declared value still runs the steps", func(t *testing.T) {
		steps, code, err := run(t, "maturity-level-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if steps == 0 {
			t.Error("no steps ran for a declared applicability value")
		}
		if code != shared.TestFail {
			t.Errorf("exit code = %d, want TestFail (%d) from the counted failing steps", code, shared.TestFail)
		}
	})
}
