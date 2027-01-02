package pluginkit

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/hashicorp/go-hclog"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

// catalogUsing returns a catalog with one control and one requirement whose
// applicability lists values. The requirement id is CCC.Core.C01.TR01.
func catalogUsing(id string, values ...string) *gemara.ControlCatalog {
	catalog := getTestCatalogWithID(id)
	catalog.Controls[0].AssessmentRequirements[0].Applicability = values
	return catalog
}

// declaring adds applicability groups to a catalog's metadata.
func declaring(catalog *gemara.ControlCatalog, groups ...string) *gemara.ControlCatalog {
	for _, group := range groups {
		catalog.Metadata.ApplicabilityGroups = append(catalog.Metadata.ApplicabilityGroups, gemara.Group{Id: group, Title: group})
	}
	return catalog
}

// titled adds one applicability group with a title distinct from its id, the
// way OSPS Baseline declares id maturity-1 with title "Maturity Level 1".
func titled(catalog *gemara.ControlCatalog, id, title string) *gemara.ControlCatalog {
	catalog.Metadata.ApplicabilityGroups = append(catalog.Metadata.ApplicabilityGroups, gemara.Group{Id: id, Title: title})
	return catalog
}

// orchestratorWith registers a suite for each catalog. requested is
// policy.catalogs; nil requests every catalog.
func orchestratorWith(applicability, requested []string, catalogs ...*gemara.ControlCatalog) *EvaluationOrchestrator {
	cfg := &config.Config{Logger: hclog.NewNullLogger(), Policy: config.Policy{Applicability: applicability, ControlCatalogs: requested}}
	o := &EvaluationOrchestrator{config: cfg}
	for _, catalog := range catalogs {
		o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: catalog.Metadata.Id, catalog: catalog, source: catalog})
		if requested == nil {
			cfg.Policy.ControlCatalogs = append(cfg.Policy.ControlCatalogs, catalog.Metadata.Id)
		}
	}
	return o
}

func TestCheckApplicability(t *testing.T) {
	tests := []struct {
		name          string
		applicability []string
		requested     []string // policy.catalogs; nil requests every catalog
		catalogs      []*gemara.ControlCatalog
		wantCatalog   string // catalog the error names; empty means no error
		wantInUse     string // substring listing that catalog's values in use
	}{
		{
			name:          "all values used",
			applicability: []string{"maturity-1", "maturity-2"},
			catalogs:      []*gemara.ControlCatalog{catalogUsing("cat-a", "maturity-1", "maturity-2", "maturity-3")},
		},
		{
			name:          "an unused value beside a used one runs",
			applicability: []string{"maturity-1", "maturity-4"},
			catalogs:      []*gemara.ControlCatalog{catalogUsing("cat-a", "maturity-1", "maturity-2", "maturity-3")},
		},
		{
			name:          "a value that is neither an id nor a declared title fails",
			applicability: []string{"Maturity Level 1"},
			catalogs:      []*gemara.ControlCatalog{declaring(catalogUsing("cat-a", "maturity-1"), "maturity-1")},
			wantCatalog:   "cat-a",
			wantInUse:     `["maturity-1"]`,
		},
		{
			name:          "a declared group title resolves to its id",
			applicability: []string{"Maturity Level 1"},
			catalogs:      []*gemara.ControlCatalog{titled(catalogUsing("cat-a", "maturity-1"), "maturity-1", "Maturity Level 1")},
		},
		{
			name:          "a title resolves beside an id",
			applicability: []string{"Maturity Level 2", "maturity-1"},
			catalogs: []*gemara.ControlCatalog{titled(titled(catalogUsing("cat-a", "maturity-2"),
				"maturity-1", "Maturity Level 1"), "maturity-2", "Maturity Level 2")},
		},
		{
			name:          "a title of a group no requirement uses still fails",
			applicability: []string{"Maturity Level 2"},
			catalogs: []*gemara.ControlCatalog{titled(titled(catalogUsing("cat-a", "maturity-1"),
				"maturity-1", "Maturity Level 1"), "maturity-2", "Maturity Level 2")},
			wantCatalog: "cat-a",
			wantInUse:   `["maturity-1"]`,
		},
		{
			name:          "titles match exactly, not case-insensitively",
			applicability: []string{"maturity level 1"},
			catalogs:      []*gemara.ControlCatalog{titled(catalogUsing("cat-a", "maturity-1"), "maturity-1", "Maturity Level 1")},
			wantCatalog:   "cat-a",
			wantInUse:     `["maturity-1"]`,
		},
		{
			name:          "declared group that no requirement uses",
			applicability: []string{"maturity-2"},
			catalogs:      []*gemara.ControlCatalog{declaring(catalogUsing("cat-a", "maturity-1"), "maturity-1", "maturity-2")},
			wantCatalog:   "cat-a",
			wantInUse:     `["maturity-1"]`,
		},
		{
			name:          "catalog without groups is checked against its requirements",
			applicability: []string{"tlp-green"},
			catalogs:      []*gemara.ControlCatalog{catalogUsing("cat-a", "tlp-green")},
		},
		{
			name:          "catalog without groups still fails when nothing matches",
			applicability: []string{"nope"},
			catalogs:      []*gemara.ControlCatalog{catalogUsing("cat-a", "tlp-green")},
			wantCatalog:   "cat-a",
			wantInUse:     `["tlp-green"]`,
		},
		{
			name:          "each requested catalog matches one of the values",
			applicability: []string{"maturity-1", "tlp-green"},
			catalogs: []*gemara.ControlCatalog{
				catalogUsing("cat-a", "maturity-1"),
				catalogUsing("cat-b", "tlp-green", "tlp-amber"),
			},
		},
		{
			name:          "a requested catalog that no value matches fails",
			applicability: []string{"tlp-green"},
			catalogs: []*gemara.ControlCatalog{
				catalogUsing("cat-a", "maturity-1"),
				catalogUsing("cat-b", "tlp-green"),
			},
			wantCatalog: "cat-a",
			wantInUse:   `["maturity-1"]`,
		},
		{
			name:          "value used only by an unrequested catalog",
			applicability: []string{"tlp-green"},
			requested:     []string{"cat-a"},
			catalogs: []*gemara.ControlCatalog{
				catalogUsing("cat-a", "maturity-1"),
				catalogUsing("cat-b", "tlp-green"),
			},
			wantCatalog: "cat-a",
			wantInUse:   `["maturity-1"]`,
		},
		{
			name:          "an unrequested catalog is not checked",
			applicability: []string{"maturity-1"},
			requested:     []string{"cat-a"},
			catalogs: []*gemara.ControlCatalog{
				catalogUsing("cat-a", "maturity-1"),
				catalogUsing("cat-b", "tlp-green"),
			},
		},
		{
			name:          "no requirement lists a value: nothing to check against, so skipped",
			applicability: []string{"anything"},
			catalogs:      []*gemara.ControlCatalog{catalogUsing("cat-a"), catalogUsing("cat-b")},
		},
		{
			name:          "requested catalog matches no suite",
			applicability: []string{"nope"},
			requested:     []string{"cat-z"},
			catalogs:      []*gemara.ControlCatalog{catalogUsing("cat-a", "maturity-1")},
		},
		{
			name:          "no suites registered",
			applicability: []string{"maturity-1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := orchestratorWith(tt.applicability, tt.requested, tt.catalogs...)
			err := o.checkApplicability(plannedSuites(o))
			if tt.wantCatalog == "" {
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
			for _, want := range []string{fmt.Sprintf("%q", tt.applicability), fmt.Sprintf("catalog %q", tt.wantCatalog), tt.wantInUse} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %s", err, want)
				}
			}
			if got := ExitCodeFor(nil, err); got != shared.BadUsage {
				t.Errorf("exit code = %d, want BadUsage (%d)", got, shared.BadUsage)
			}
		})
	}
}

// TestCheckApplicability_WarnsAboutUnusedValues: a value no requested
// requirement uses is logged once when other values match.
func TestCheckApplicability_WarnsAboutUnusedValues(t *testing.T) {
	var out bytes.Buffer
	o := orchestratorWith([]string{"maturity-1", "maturity2", "maturity2"}, nil, catalogUsing("cat-a", "maturity-1", "maturity-2"))
	o.config.Logger = hclog.New(&hclog.LoggerOptions{Output: &out, Level: hclog.Warn})
	if err := o.checkApplicability(plannedSuites(o)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := out.String(); !strings.Contains(got, `unused=["maturity2"]`) {
		t.Errorf("warning %q does not name the unused value once", got)
	}

	out.Reset()
	o.config.Policy.Applicability = []string{"maturity-1", "maturity-2"}
	if err := o.checkApplicability(plannedSuites(o)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("unexpected warning when every value is used: %q", out.String())
	}
}

// mobilizeCounting runs Mobilize with one suite per source catalog, every
// requirement id in stepIDs mapped to a failing step that counts its calls,
// and only requested in policy.catalogs. refs are the reference catalogs
// imports resolve against.
func mobilizeCounting(t *testing.T, requested string, applicability []string, refs map[string]*gemara.ControlCatalog, stepIDs []string, sources ...*gemara.ControlCatalog) (steps, code int, err error) {
	t.Helper()
	cfg := setBasicConfig()
	cfg.Policy.ControlCatalogs = []string{requested}
	cfg.Policy.Applicability = applicability
	counting := func(_ interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
		steps++
		return gemara.Failed, "counted", gemara.High
	}
	stepMap := map[string][]gemara.AssessmentStep{}
	for _, id := range stepIDs {
		stepMap[id] = []gemara.AssessmentStep{counting}
	}
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, referenceCatalogs: refs}
	for _, source := range sources {
		o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: source.Metadata.Id, source: source, config: cfg, steps: stepMap})
	}
	err = o.Mobilize()
	return steps, ExitCodeFor(o, err), err
}

func wantBadUsage(t *testing.T, steps, code int, err error, value string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), value) {
		t.Fatalf("want an error naming %s, got %v", value, err)
	}
	if code != shared.BadUsage {
		t.Errorf("exit code = %d, want BadUsage (%d)", code, shared.BadUsage)
	}
	if steps != 0 {
		t.Errorf("%d steps ran before the check", steps)
	}
}

func wantStepsRan(t *testing.T, steps, code int, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if steps == 0 {
		t.Error("no steps ran")
	}
	if code != shared.TestFail {
		t.Errorf("exit code = %d, want TestFail (%d) from the counted failing steps", code, shared.TestFail)
	}
}

// TestMobilize_UnknownApplicabilityFailsBeforeAnyStepRuns is the shape of the
// bug: a catalog uses maturity-level-1, the config asks for maturity-1, and
// the run used to exit TestPass with no step executed.
func TestMobilize_UnknownApplicabilityFailsBeforeAnyStepRuns(t *testing.T) {
	ids, _ := getAllRequirementIds()
	catalog := func() *gemara.ControlCatalog {
		return declaring(catalogUsing("CCC.ObjStor", "maturity-level-1"), "maturity-level-1")
	}

	t.Run("typo fails with BadUsage and runs nothing", func(t *testing.T) {
		steps, code, err := mobilizeCounting(t, "CCC.ObjStor", []string{"maturity-1"}, nil, ids, catalog())
		wantBadUsage(t, steps, code, err, "maturity-1")
		if !strings.Contains(err.Error(), "maturity-level-1") {
			t.Errorf("error %q does not list the value in use", err)
		}
	})

	t.Run("used value still runs the steps", func(t *testing.T) {
		steps, code, err := mobilizeCounting(t, "CCC.ObjStor", []string{"maturity-level-1"}, nil, ids, catalog())
		wantStepsRan(t, steps, code, err)
	})
}

// TestMobilize_ApplicabilityCheckUsesRequestedCatalogs registers two suites
// and requests only cat-a.
func TestMobilize_ApplicabilityCheckUsesRequestedCatalogs(t *testing.T) {
	ids, _ := getAllRequirementIds()

	t.Run("value used only by an unrequested catalog fails", func(t *testing.T) {
		steps, code, err := mobilizeCounting(t, "cat-a", []string{"tlp-green"}, nil, ids,
			declaring(catalogUsing("cat-a", "maturity-1"), "maturity-1"),
			declaring(catalogUsing("cat-b", "tlp-green"), "tlp-green"))
		wantBadUsage(t, steps, code, err, "tlp-green")
	})

	t.Run("catalog without groups runs beside an unrequested catalog with groups", func(t *testing.T) {
		steps, code, err := mobilizeCounting(t, "cat-a", []string{"tlp-green"}, nil, ids,
			catalogUsing("cat-a", "tlp-green"),
			declaring(catalogUsing("cat-b", "maturity-1"), "maturity-1"))
		wantStepsRan(t, steps, code, err)
	})
}

// TestMobilize_ApplicabilityComesFromRequirements checks the values requirements
// list, not the groups a catalog declares.
func TestMobilize_ApplicabilityComesFromRequirements(t *testing.T) {
	t.Run("declared group that no requirement uses fails", func(t *testing.T) {
		ids, _ := getAllRequirementIds()
		steps, code, err := mobilizeCounting(t, "cat-a", []string{"maturity-2"}, nil, ids,
			declaring(catalogUsing("cat-a", "maturity-1"), "maturity-1", "maturity-2"))
		wantBadUsage(t, steps, code, err, "maturity-2")
	})

	t.Run("value used only by imported requirements runs", func(t *testing.T) {
		primary := declaring(catalogUsing("primary", "tlp-green"), "tlp-green")
		primary.Imports = []gemara.MultiEntryMapping{{ReferenceId: "imported", Entries: []gemara.ArtifactMapping{{ReferenceId: "I-1"}}}}
		imported := declaring(&gemara.ControlCatalog{
			Metadata: gemara.Metadata{Id: "imported"},
			Controls: []gemara.Control{{Id: "I-1", Objective: "imported objective", AssessmentRequirements: []gemara.AssessmentRequirement{
				{Id: "I-1.TR01", Text: "imported requirement", Applicability: []string{"maturity-1"}},
			}}},
		}, "maturity-1")
		refs := map[string]*gemara.ControlCatalog{"primary": primary, "imported": imported}
		steps, code, err := mobilizeCounting(t, "primary", []string{"maturity-1"}, refs, []string{"I-1.TR01"}, primary)
		wantStepsRan(t, steps, code, err)
		if steps != 1 {
			t.Errorf("%d steps ran, want 1 from the imported requirement", steps)
		}
	})
}

// plannedSuites returns the suites Mobilize would plan, as it passes them to
// checkApplicability.
func plannedSuites(o *EvaluationOrchestrator) []*EvaluationSuite {
	planned, _, _, _ := o.planSuites()
	return planned
}

// TestResolveApplicability covers how configured values map to the values
// requirements are matched against.
func TestResolveApplicability(t *testing.T) {
	suiteFor := func(catalog *gemara.ControlCatalog) *EvaluationSuite {
		return &EvaluationSuite{CatalogId: catalog.Metadata.Id, catalog: catalog, source: catalog}
	}
	tests := []struct {
		name       string
		configured []string
		suite      *EvaluationSuite
		want       []string
	}{
		{
			name:       "id kept",
			configured: []string{"maturity-1"},
			suite:      suiteFor(titled(catalogUsing("cat-a", "maturity-1"), "maturity-1", "Maturity Level 1")),
			want:       []string{"maturity-1"},
		},
		{
			name:       "title becomes id",
			configured: []string{"Maturity Level 1"},
			suite:      suiteFor(titled(catalogUsing("cat-a", "maturity-1"), "maturity-1", "Maturity Level 1")),
			want:       []string{"maturity-1"},
		},
		{
			name:       "unknown value kept as configured",
			configured: []string{"nope"},
			suite:      suiteFor(titled(catalogUsing("cat-a", "maturity-1"), "maturity-1", "Maturity Level 1")),
			want:       []string{"nope"},
		},
		{
			name:       "an id wins over a title that spells the same",
			configured: []string{"tlp-red"},
			suite: suiteFor(titled(titled(catalogUsing("cat-a", "tlp-red", "strict"),
				"tlp-red", "TLP Red"), "strict", "tlp-red")),
			want: []string{"tlp-red"},
		},
		{
			name:       "a repeated title resolves to every group with it",
			configured: []string{"High"},
			suite: suiteFor(titled(titled(catalogUsing("cat-a", "a-high", "b-high"),
				"a-high", "High"), "b-high", "High")),
			want: []string{"a-high", "b-high"},
		},
		{
			name:       "duplicates after resolution collapse, order kept",
			configured: []string{"Maturity Level 1", "maturity-1", "tlp-green"},
			suite:      suiteFor(titled(catalogUsing("cat-a", "maturity-1", "tlp-green"), "maturity-1", "Maturity Level 1")),
			want:       []string{"maturity-1", "tlp-green"},
		},
		{
			name:       "empty configuration resolves to an empty, non-nil list",
			configured: nil,
			suite:      suiteFor(catalogUsing("cat-a", "maturity-1")),
			want:       []string{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveApplicability(tt.suite, tt.configured, usedApplicability(tt.suite))
			if got == nil {
				t.Fatal("resolveApplicability returned nil")
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestMobilize_ApplicabilityTitleRunsSteps is the shape of #685: a config names
// the group by its title. The check must pass and requirement matching must use
// the resolved id too; fixing only the check would mark every requirement Not
// Applicable and pass with no step run (#401).
func TestMobilize_ApplicabilityTitleRunsSteps(t *testing.T) {
	ids, _ := getAllRequirementIds()
	catalog := func() *gemara.ControlCatalog {
		return titled(catalogUsing("CCC.ObjStor", "maturity-1"), "maturity-1", "Maturity Level 1")
	}

	t.Run("title runs the steps", func(t *testing.T) {
		steps, code, err := mobilizeCounting(t, "CCC.ObjStor", []string{"Maturity Level 1"}, nil, ids, catalog())
		wantStepsRan(t, steps, code, err)
	})

	t.Run("id still runs the steps", func(t *testing.T) {
		steps, code, err := mobilizeCounting(t, "CCC.ObjStor", []string{"maturity-1"}, nil, ids, catalog())
		wantStepsRan(t, steps, code, err)
	})

	t.Run("title of an imported catalog's group runs the imported requirement", func(t *testing.T) {
		primary := declaring(catalogUsing("primary", "tlp-green"), "tlp-green")
		primary.Imports = []gemara.MultiEntryMapping{{ReferenceId: "imported", Entries: []gemara.ArtifactMapping{{ReferenceId: "I-1"}}}}
		imported := titled(&gemara.ControlCatalog{
			Metadata: gemara.Metadata{Id: "imported"},
			Controls: []gemara.Control{{Id: "I-1", Objective: "imported objective", AssessmentRequirements: []gemara.AssessmentRequirement{
				{Id: "I-1.TR01", Text: "imported requirement", Applicability: []string{"maturity-1"}},
			}}},
		}, "maturity-1", "Maturity Level 1")
		refs := map[string]*gemara.ControlCatalog{"primary": primary, "imported": imported}
		steps, code, err := mobilizeCounting(t, "primary", []string{"Maturity Level 1"}, refs, []string{"I-1.TR01"}, primary)
		wantStepsRan(t, steps, code, err)
		if steps != 1 {
			t.Errorf("%d steps ran, want 1 from the imported requirement", steps)
		}
	})
}

// TestCheckApplicability_TitleIsNotReportedUnused: a title that resolves to a
// used id is not logged as unused.
func TestCheckApplicability_TitleIsNotReportedUnused(t *testing.T) {
	var out bytes.Buffer
	o := orchestratorWith([]string{"Maturity Level 1", "Maturity Level 9"}, nil,
		titled(catalogUsing("cat-a", "maturity-1"), "maturity-1", "Maturity Level 1"))
	o.config.Logger = hclog.New(&hclog.LoggerOptions{Output: &out, Level: hclog.Warn})
	if err := o.checkApplicability(plannedSuites(o)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := out.String(); !strings.Contains(got, `unused=["Maturity Level 9"]`) {
		t.Errorf("warning %q should name only the value that matched nothing", got)
	}
}
