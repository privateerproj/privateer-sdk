package pluginkit

import (
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/gemaraproj/go-gemara/gemaraconv"

	"github.com/goccy/go-yaml"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

func TestEvaluationOrchestrator_AddLoader(t *testing.T) {
	orchestrator := &EvaluationOrchestrator{}

	testLoader := func(cfg *config.Config) (interface{}, error) {
		return "test-payload", nil
	}

	orchestrator.AddLoader(testLoader)

	if orchestrator.loader == nil {
		t.Error("Expected loader to be set")
	}

	// Test that the loader works
	result, err := orchestrator.loader(nil)
	if err != nil {
		t.Errorf("Unexpected error from loader: %v", err)
	}
	if result != "test-payload" {
		t.Errorf("Expected 'test-payload', got %v", result)
	}
}

func TestEvaluationOrchestrator_AddRequiredVars(t *testing.T) {
	orchestrator := &EvaluationOrchestrator{}

	vars := []string{"VAR1", "VAR2", "VAR3"}
	orchestrator.AddRequiredVars(vars)

	if len(orchestrator.requiredVars) != len(vars) {
		t.Errorf("Expected %d vars, got %d", len(vars), len(orchestrator.requiredVars))
	}

	for i, expectedVar := range vars {
		if orchestrator.requiredVars[i] != expectedVar {
			t.Errorf("Expected var %d to be %s, got %s", i, expectedVar, orchestrator.requiredVars[i])
		}
	}
}

func TestEvaluationOrchestrator_AddReferenceCatalogs(t *testing.T) {
	t.Run("Empty Directory Name", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}

		err := orchestrator.AddReferenceCatalogs("", testDataFS)
		if err == nil {
			t.Error("Expected error for empty directory name")
		}

		if !strings.Contains(err.Error(), "data directory name cannot be empty") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})

	t.Run("Non-existent Directory", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		var emptyFS embed.FS

		err := orchestrator.AddReferenceCatalogs("non-existent", emptyFS)
		if err == nil {
			t.Error("Expected error for non-existent directory")
		}

		if !strings.Contains(err.Error(), "no contents found in directory") {
			t.Errorf("Expected specific error message, got: %v", err)
		}
	})

	t.Run("Nil Reference Catalogs Map", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		orchestrator.referenceCatalogs = nil

		err := orchestrator.AddReferenceCatalogs("catalog-test-data/valid", testDataFS)
		if err != nil {
			// This might fail due to catalog validation, which is expected
			t.Logf("Expected error due to catalog validation: %v", err)
		}

		if orchestrator.referenceCatalogs == nil {
			t.Error("Expected referenceCatalogs to be initialized")
		}
	})
}

func TestEvaluationOrchestrator_AddEvaluationSuite(t *testing.T) {
	t.Run("Error Without Reference Catalogs", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}

		testLoader := func(cfg *config.Config) (interface{}, error) {
			return "test-payload", nil
		}
		steps := map[string][]gemara.AssessmentStep{
			"test-requirement": {step_Pass},
		}

		err := orchestrator.AddEvaluationSuite("test-catalog", testLoader, steps)
		if err == nil {
			t.Error("Expected error when no reference catalogs are set")
		}

		if len(orchestrator.possibleSuites) != 0 {
			t.Errorf("Expected 0 suites, got %d", len(orchestrator.possibleSuites))
		}
	})
}

func TestEvaluationOrchestrator_AddEvaluationSuite_DeduplicatesCatalogId(t *testing.T) {
	orchestrator := &EvaluationOrchestrator{}
	catalog := getTestCatalogWithRequirements()
	orchestrator.referenceCatalogs = map[string]*gemara.ControlCatalog{
		catalog.Metadata.Id: catalog,
	}

	steps := createPassingStepsMap()

	err := orchestrator.AddEvaluationSuite(catalog.Metadata.Id, nil, steps)
	if err != nil {
		t.Fatalf("First AddEvaluationSuite failed: %v", err)
	}

	// Second call with same catalog ID should be silently ignored
	err = orchestrator.AddEvaluationSuite(catalog.Metadata.Id, nil, steps)
	if err != nil {
		t.Fatalf("Second AddEvaluationSuite failed: %v", err)
	}

	if len(orchestrator.possibleSuites) != 1 {
		t.Errorf("Expected 1 suite (deduped), got %d", len(orchestrator.possibleSuites))
	}
}

func TestEvaluationOrchestrator_Mobilize_BreaksAfterMatch(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "test-mobilize-break-")
	if err != nil {
		t.Fatalf("Failed to create temp directory: %v", err)
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	cfg := setBasicConfig()
	cfg.Policy.ControlCatalogs = []string{"CCC.ObjStor"}
	cfg.Write = true
	cfg.WriteDirectory = tmpDir
	cfg.Output = "yaml"

	catalog := getTestCatalogWithRequirements()
	steps := createPassingStepsMap()

	// Manually construct two suites with the same CatalogId to test break behavior
	orchestrator := &EvaluationOrchestrator{
		ServiceName: "test-service",
		PluginName:  "test-plugin",
		config:      cfg,
		possibleSuites: []*EvaluationSuite{
			{CatalogId: "CCC.ObjStor", catalog: catalog, steps: steps, config: cfg},
			{CatalogId: "CCC.ObjStor", catalog: catalog, steps: steps, config: cfg},
		},
	}

	err = orchestrator.Mobilize()
	if err != nil {
		t.Fatalf("Mobilize failed: %v", err)
	}

	// Should only execute the first matching suite due to break
	if len(orchestrator.Evaluation_Suites) != 1 {
		t.Errorf("Expected 1 suite (break after first match), got %d", len(orchestrator.Evaluation_Suites))
	}

	// Mobilize must leave each executed suite's EvaluationLog self-describing.
	log := orchestrator.Evaluation_Suites[0].EvaluationLog
	if log.Metadata.Type != gemara.EvaluationLogArtifact {
		t.Errorf("expected stamped artifact type after Mobilize, got %v", log.Metadata.Type)
	}
	if log.Target.Id == "" {
		t.Error("expected stamped target id after Mobilize, got empty")
	}
}

func TestEvaluationOrchestrator_AddEvaluationSuiteForAllCatalogs(t *testing.T) {
	t.Run("Error Without Reference Catalogs", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		steps := map[string][]gemara.AssessmentStep{
			"test-requirement": {step_Pass},
		}

		err := orchestrator.AddEvaluationSuiteForAllCatalogs(nil, steps)
		if err == nil {
			t.Error("Expected error when no reference catalogs are loaded")
		}
		if !strings.Contains(err.Error(), "no catalogs declared or loaded") {
			t.Errorf("Expected 'no catalogs declared or loaded' error, got: %v", err)
		}
	})

	t.Run("Error With Zero Controls Catalog", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		catalog := &gemara.ControlCatalog{
			Metadata: gemara.Metadata{Id: "empty-catalog"},
			Controls: []gemara.Control{},
		}
		orchestrator.referenceCatalogs = map[string]*gemara.ControlCatalog{
			catalog.Metadata.Id: catalog,
		}

		err := orchestrator.AddEvaluationSuiteForAllCatalogs(nil, map[string][]gemara.AssessmentStep{})
		if err == nil {
			t.Error("Expected error for catalog with zero controls")
		}
		if !strings.Contains(err.Error(), "no controls provided") {
			t.Errorf("Expected 'no controls provided' error, got: %v", err)
		}
	})

	t.Run("Registers Suite For Each Catalog", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		catalog1 := getTestCatalogWithID("CCC.ObjStor")
		catalog2 := getTestCatalogWithID("CCC.ObjStor-v2")
		orchestrator.referenceCatalogs = map[string]*gemara.ControlCatalog{
			catalog1.Metadata.Id: catalog1,
			catalog2.Metadata.Id: catalog2,
		}

		steps := map[string][]gemara.AssessmentStep{
			"CCC.Core.C01.TR01": {step_Pass},
		}

		err := orchestrator.AddEvaluationSuiteForAllCatalogs(nil, steps)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}

		if len(orchestrator.possibleSuites) != 2 {
			t.Errorf("Expected 2 suites (one per catalog), got %d",
				len(orchestrator.possibleSuites))
		}

		// Verify each catalog got its own suite
		suiteIDs := make(map[string]bool)
		for _, suite := range orchestrator.possibleSuites {
			suiteIDs[suite.CatalogId] = true
		}
		if !suiteIDs["CCC.ObjStor"] || !suiteIDs["CCC.ObjStor-v2"] {
			t.Errorf("Expected suites for both catalogs, got: %v", suiteIDs)
		}
	})

	t.Run("Uses Provided Loader", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		catalog := getTestCatalogWithRequirements()
		orchestrator.referenceCatalogs = map[string]*gemara.ControlCatalog{
			catalog.Metadata.Id: catalog,
		}

		testLoader := func(cfg *config.Config) (interface{}, error) {
			return "suite-specific-payload", nil
		}
		steps := map[string][]gemara.AssessmentStep{
			"CCC.Core.C01.TR01": {step_Pass},
		}

		err := orchestrator.AddEvaluationSuiteForAllCatalogs(testLoader, steps)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}

		if len(orchestrator.possibleSuites) != 1 {
			t.Errorf("Expected 1 suite for single catalog, got %d", len(orchestrator.possibleSuites))
		}

		for _, suite := range orchestrator.possibleSuites {
			if suite.loader == nil {
				t.Error("Expected suite loader to be set")
			}
		}
	})

	t.Run("Nil Steps", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		catalog := getTestCatalogWithRequirements()
		orchestrator.referenceCatalogs = map[string]*gemara.ControlCatalog{
			catalog.Metadata.Id: catalog,
		}

		err := orchestrator.AddEvaluationSuiteForAllCatalogs(nil, nil)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}

		if len(orchestrator.possibleSuites) != 1 {
			t.Errorf("Expected 1 suite, got %d", len(orchestrator.possibleSuites))
		}
		if orchestrator.possibleSuites[0].steps != nil {
			t.Error("Expected nil steps to be preserved")
		}
	})

	t.Run("Empty Steps", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		catalog := getTestCatalogWithRequirements()
		orchestrator.referenceCatalogs = map[string]*gemara.ControlCatalog{
			catalog.Metadata.Id: catalog,
		}

		emptySteps := map[string][]gemara.AssessmentStep{}
		err := orchestrator.AddEvaluationSuiteForAllCatalogs(nil, emptySteps)
		if err != nil {
			t.Fatalf("Unexpected error: %v", err)
		}

		if len(orchestrator.possibleSuites) != 1 {
			t.Errorf("Expected 1 suite, got %d", len(orchestrator.possibleSuites))
		}
		if len(orchestrator.possibleSuites[0].steps) != 0 {
			t.Error("Expected empty steps map to be preserved")
		}
	})
}

func TestEvaluationOrchestrator_Mobilize_UnmatchedCatalogs(t *testing.T) {
	t.Run("Error When No Requested Catalogs Match", func(t *testing.T) {
		cfg := setBasicConfig()
		cfg.Policy.ControlCatalogs = []string{"nonexistent-catalog"}

		orchestrator := &EvaluationOrchestrator{
			ServiceName: "test-service",
			PluginName:  "test-plugin",
			config:      cfg,
			possibleSuites: []*EvaluationSuite{
				{CatalogId: "catalog-a", config: cfg},
				{CatalogId: "catalog-b", config: cfg},
			},
		}

		err := orchestrator.Mobilize()
		if err == nil {
			t.Fatal("Expected error when no catalogs match")
		}
		if !strings.Contains(err.Error(), "no requested catalogs matched available suites") {
			t.Errorf("Expected 'no requested catalogs matched' error, got: %v", err)
		}
	})

	t.Run("Repeated Calls Clear Prior Results", func(t *testing.T) {
		tmpDir, err := os.MkdirTemp("", "test-mobilize-repeated-")
		if err != nil {
			t.Fatalf("Failed to create temp directory: %v", err)
		}
		defer func() {
			_ = os.RemoveAll(tmpDir)
		}()

		cfg := setBasicConfig()
		cfg.Write = true
		cfg.WriteDirectory = tmpDir
		cfg.Output = "yaml"

		catalog := getTestCatalogWithRequirements()
		steps := createPassingStepsMap()

		orchestrator := &EvaluationOrchestrator{
			ServiceName: "test-service",
			PluginName:  "test-plugin",
			config:      cfg,
			possibleSuites: []*EvaluationSuite{
				{
					CatalogId: "CCC.ObjStor",
					catalog:   catalog,
					steps:     steps,
					config:    cfg,
				},
			},
		}

		// First call matches
		cfg.Policy.ControlCatalogs = []string{"CCC.ObjStor"}
		err = orchestrator.Mobilize()
		if err != nil {
			t.Fatalf("First Mobilize() call failed: %v", err)
		}
		if len(orchestrator.Evaluation_Suites) != 1 {
			t.Fatalf("Expected 1 suite after first call, got %d", len(orchestrator.Evaluation_Suites))
		}

		// Second call with non-matching catalog should error, not silently succeed
		cfg.Policy.ControlCatalogs = []string{"nonexistent-catalog"}
		err = orchestrator.Mobilize()
		if err == nil {
			t.Fatal("Expected error on second Mobilize() with unmatched catalogs")
		}
		if !strings.Contains(err.Error(), "no requested catalogs matched available suites") {
			t.Errorf("Expected 'no requested catalogs matched' error, got: %v", err)
		}
	})

	t.Run("Partial Match Succeeds With Warning", func(t *testing.T) {
		tmpDir, err := os.MkdirTemp("", "test-mobilize-")
		if err != nil {
			t.Fatalf("Failed to create temp directory: %v", err)
		}
		defer func() {
			_ = os.RemoveAll(tmpDir)
		}()

		cfg := setBasicConfig()
		cfg.Policy.ControlCatalogs = []string{"CCC.ObjStor", "nonexistent-catalog"}
		cfg.Write = true
		cfg.WriteDirectory = tmpDir
		cfg.Output = "yaml"

		catalog := getTestCatalogWithRequirements()
		steps := createPassingStepsMap()

		orchestrator := &EvaluationOrchestrator{
			ServiceName: "test-service",
			PluginName:  "test-plugin",
			config:      cfg,
			possibleSuites: []*EvaluationSuite{
				{
					CatalogId: "CCC.ObjStor",
					catalog:   catalog,
					steps:     steps,
					config:    cfg,
				},
			},
		}

		err = orchestrator.Mobilize()
		if err != nil {
			t.Errorf("Expected partial match to succeed, got error: %v", err)
		}
		if len(orchestrator.Evaluation_Suites) != 1 {
			t.Errorf("Expected 1 executed suite, got %d", len(orchestrator.Evaluation_Suites))
		}
	})
}

func TestEvaluationOrchestrator_Integration(t *testing.T) {
	t.Run("Basic Setup", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{
			ServiceName:   "test-service",
			PluginName:    "test-plugin",
			PluginUri:     "test-uri",
			PluginVersion: "1.0.0",
		}

		// Add loader
		testLoader := func(cfg *config.Config) (interface{}, error) {
			return "test-payload", nil
		}
		orchestrator.AddLoader(testLoader)

		// Add required vars
		vars := []string{"TEST_VAR"}
		orchestrator.AddRequiredVars(vars)

		// Verify basic components are set
		if orchestrator.loader == nil {
			t.Error("Expected loader to be set")
		}
		if len(orchestrator.requiredVars) != 1 {
			t.Error("Expected 1 required var")
		}
		if orchestrator.ServiceName != "test-service" {
			t.Error("Expected service name to be set")
		}
		if orchestrator.PluginName != "test-plugin" {
			t.Error("Expected plugin name to be set")
		}
	})
}

func createTestEvalLog() gemara.EvaluationLog {
	return gemara.EvaluationLog{
		Evaluations: []*gemara.ControlEvaluation{
			passingEvaluation(),
		},
		Metadata: gemara.Metadata{
			Author: gemara.Actor{
				Name:    "test-plugin",
				Uri:     "https://github.com/test/repo",
				Version: "1.0.0",
			},
		},
	}
}

func BenchmarkGetImportedControls(b *testing.B) {
	primary := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "primary"},
		Controls: []gemara.Control{
			{Id: "P-1"},
		},
		Imports: []gemara.MultiEntryMapping{
			{
				ReferenceId: "imported",
				Entries: []gemara.ArtifactMapping{
					{ReferenceId: "I-1"},
					{ReferenceId: "I-2"},
				},
			},
		},
	}
	imported := &gemara.ControlCatalog{
		Metadata: gemara.Metadata{Id: "imported"},
		Controls: []gemara.Control{
			{Id: "I-1"},
			{Id: "I-2"},
			{Id: "I-3"},
		},
	}
	refs := map[string]*gemara.ControlCatalog{
		"primary":  primary,
		"imported": imported,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = getImportedControls(primary, refs)
	}
}

func BenchmarkGetPluginCatalogs(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, err := getPluginCatalogs("catalog-test-data/valid", testDataFS)
		if err != nil {
			b.Fatalf("getPluginCatalogs failed: %v", err)
		}
	}
}

func TestEvaluationOrchestrator_WriteResults_SARIF(t *testing.T) {
	tests := []struct {
		name      string
		pluginUri string
		catalog   *gemara.ControlCatalog
	}{
		{name: "with PluginUri, no catalog", pluginUri: "https://github.com/test/repo"},
		{name: "without PluginUri, no catalog", pluginUri: ""},
		{name: "with catalog enrichment", pluginUri: "https://github.com/test/repo", catalog: getTestCatalogWithRequirements()},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir, err := os.MkdirTemp("", "test-sarif-")
			if err != nil {
				t.Fatalf("Failed to create temp directory: %v", err)
			}
			defer func() {
				_ = os.RemoveAll(tmpDir)
			}()

			cfg := setBasicConfig()
			cfg.Output = "sarif"
			cfg.Write = true
			cfg.WriteDirectory = tmpDir

			orchestrator := &EvaluationOrchestrator{
				ServiceName:   "test-service",
				PluginName:    "test-plugin",
				PluginUri:     tc.pluginUri,
				PluginVersion: "1.0.0",
				config:        cfg,
			}

			// One assessment per result class the converter emits; NotRun is skipped.
			evalLog := createTestEvalLog()
			evalLog.Evaluations = append(evalLog.Evaluations, failingEvaluation(), needsReviewEvaluation())
			evalLog.Evaluations[0].AssessmentLogs[0].Result = gemara.Passed
			evalLog.Evaluations[1].AssessmentLogs[0].Result = gemara.Failed
			evalLog.Evaluations[2].AssessmentLogs[0].Result = gemara.NeedsReview

			suite := &EvaluationSuite{
				CatalogId:     "test-catalog",
				EvaluationLog: evalLog,
				catalog:       tc.catalog,
				config:        cfg,
			}

			orchestrator.Evaluation_Suites = []*EvaluationSuite{suite}

			if err := orchestrator.WriteResults(); err != nil {
				t.Fatalf("WriteResults failed: %v", err)
			}

			outPath := filepath.Join(tmpDir, "test-service", "test-service.sarif")
			data, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("expected SARIF output at %s: %v", outPath, err)
			}
			if len(data) == 0 {
				t.Fatal("SARIF output file is empty")
			}

			var report struct {
				Schema  string `json:"$schema"`
				Version string `json:"version"`
				Runs    []struct {
					Tool struct {
						Driver struct {
							Name           string `json:"name"`
							InformationURI string `json:"informationUri"`
							Version        string `json:"version"`
							Rules          []struct {
								ID string `json:"id"`
							} `json:"rules"`
						} `json:"driver"`
					} `json:"tool"`
					Results []struct {
						RuleID string `json:"ruleId"`
						Kind   string `json:"kind"`
						Level  string `json:"level"`
					} `json:"results"`
				} `json:"runs"`
			}
			if err := json.Unmarshal(data, &report); err != nil {
				t.Fatalf("SARIF output is not valid JSON: %v", err)
			}
			if report.Version != "2.1.0" {
				t.Errorf("expected SARIF version 2.1.0, got %q", report.Version)
			}
			if !strings.Contains(report.Schema, "sarif-schema-2.1.0") {
				t.Errorf("unexpected SARIF schema: %q", report.Schema)
			}
			if len(report.Runs) == 0 {
				t.Fatal("expected at least one SARIF run")
			}
			driver := report.Runs[0].Tool.Driver
			if driver.Name != "test-plugin" {
				t.Errorf("expected driver name %q, got %q", "test-plugin", driver.Name)
			}
			if driver.InformationURI != "https://github.com/test/repo" {
				t.Errorf("expected driver informationUri from EvaluationLog metadata, got %q", driver.InformationURI)
			}

			// go-gemara v0.10.0 reports status as SARIF kind; level is set only for fail.
			// Consumers filter on these, so pin them.
			want := map[string][2]string{
				"assessment-good":   {"pass", ""},
				"assessment-bad":    {"fail", "error"},
				"assessment-review": {"review", ""},
			}
			results := report.Runs[0].Results
			if len(results) != len(want) {
				t.Fatalf("expected %d SARIF results, got %d", len(want), len(results))
			}
			for _, r := range results {
				kl, ok := want[r.RuleID]
				if !ok {
					t.Errorf("unexpected SARIF result for rule %q", r.RuleID)
					continue
				}
				if r.Kind != kl[0] || r.Level != kl[1] {
					t.Errorf("rule %q: expected kind/level %q/%q, got %q/%q", r.RuleID, kl[0], kl[1], r.Kind, r.Level)
				}
			}
		})
	}
}

// writeSARIF runs WriteResults with SARIF output over suites and returns the
// bytes written to disk.
func writeSARIF(t *testing.T, suites []*EvaluationSuite) []byte {
	t.Helper()
	tmpDir := t.TempDir()

	cfg := setBasicConfig()
	cfg.Output = "sarif"
	cfg.Write = true
	cfg.WriteDirectory = tmpDir

	for _, suite := range suites {
		suite.config = cfg
	}
	orchestrator := &EvaluationOrchestrator{
		ServiceName:       "test-service",
		PluginName:        "test-plugin",
		PluginUri:         "https://github.com/test/repo",
		PluginVersion:     "1.0.0",
		Evaluation_Suites: suites,
		config:            cfg,
	}
	if err := orchestrator.WriteResults(); err != nil {
		t.Fatalf("WriteResults failed: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmpDir, "test-service", "test-service.sarif"))
	if err != nil {
		t.Fatalf("reading SARIF output: %v", err)
	}
	return data
}

// standaloneSARIF converts suite on its own, the way a single-suite run would.
func standaloneSARIF(t *testing.T, suite *EvaluationSuite) gemaraconv.SarifReport {
	t.Helper()
	data, err := gemaraconv.EvaluationLog(suite.EvaluationLog).ToSARIF(gemaraconv.WithCatalog(suite.catalog))
	if err != nil {
		t.Fatalf("ToSARIF failed: %v", err)
	}
	var report gemaraconv.SarifReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("unmarshaling standalone SARIF: %v", err)
	}
	return report
}

func TestEvaluationOrchestrator_WriteResults_SARIF_MultipleSuites(t *testing.T) {
	first := createTestEvalLog()
	first.Evaluations = append(first.Evaluations, failingEvaluation())
	first.Evaluations[0].AssessmentLogs[0].Result = gemara.Passed
	first.Evaluations[1].AssessmentLogs[0].Result = gemara.Failed

	second := createTestEvalLog()
	second.Metadata.Author.Name = "other-plugin"
	second.Evaluations = []*gemara.ControlEvaluation{needsReviewEvaluation()}
	second.Evaluations[0].AssessmentLogs[0].Result = gemara.NeedsReview

	suites := []*EvaluationSuite{
		{CatalogId: "first-catalog", EvaluationLog: first, catalog: getTestCatalogWithRequirements()},
		{CatalogId: "second-catalog", EvaluationLog: second},
	}
	data := writeSARIF(t, suites)

	if !json.Valid(data) {
		t.Fatalf("SARIF output is not valid JSON: %s", data)
	}
	var got gemaraconv.SarifReport
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshaling SARIF output: %v", err)
	}
	if got.Version != "2.1.0" {
		t.Errorf("version: got = %q, want = %q", got.Version, "2.1.0")
	}
	if !strings.Contains(got.Schema, "sarif-schema-2.1.0") {
		t.Errorf("schema: got = %q, want it to reference sarif-schema-2.1.0", got.Schema)
	}
	if len(got.Runs) != len(suites) {
		t.Fatalf("runs: got = %d, want = %d", len(got.Runs), len(suites))
	}

	wantRuleIDs := [][]string{
		{"assessment-good", "assessment-bad"},
		{"assessment-review"},
	}
	for i, suite := range suites {
		run := got.Runs[i]
		want := standaloneSARIF(t, suite).Runs[0]
		if !reflect.DeepEqual(run, want) {
			t.Errorf("run %d (%s): got = %+v, want = %+v", i, suite.CatalogId, run, want)
		}

		ruleIDs := make([]string, 0, len(run.Tool.Driver.Rules))
		for _, rule := range run.Tool.Driver.Rules {
			ruleIDs = append(ruleIDs, rule.ID)
		}
		if !slices.Equal(ruleIDs, wantRuleIDs[i]) {
			t.Errorf("run %d rules: got = %v, want = %v", i, ruleIDs, wantRuleIDs[i])
		}
		for _, result := range run.Results {
			if !slices.Contains(ruleIDs, result.RuleID) {
				t.Errorf("run %d: result ruleId %q has no rule in its own run", i, result.RuleID)
			}
		}
	}
	if gotName := got.Runs[1].Tool.Driver.Name; gotName != "other-plugin" {
		t.Errorf("run 1 driver name: got = %q, want = %q", gotName, "other-plugin")
	}
}

func TestEvaluationOrchestrator_WriteResults_SARIF_SingleSuiteMatchesConverter(t *testing.T) {
	evalLog := createTestEvalLog()
	evalLog.Evaluations = append(evalLog.Evaluations, failingEvaluation())
	evalLog.Evaluations[0].AssessmentLogs[0].Result = gemara.Passed
	evalLog.Evaluations[1].AssessmentLogs[0].Result = gemara.Failed
	suite := &EvaluationSuite{
		CatalogId:     "test-catalog",
		EvaluationLog: evalLog,
		catalog:       getTestCatalogWithRequirements(),
	}

	data := writeSARIF(t, []*EvaluationSuite{suite})

	want, err := gemaraconv.EvaluationLog(suite.EvaluationLog).ToSARIF(gemaraconv.WithCatalog(suite.catalog))
	if err != nil {
		t.Fatalf("ToSARIF failed: %v", err)
	}
	var gotDoc, wantDoc any
	if err := json.Unmarshal(data, &gotDoc); err != nil {
		t.Fatalf("unmarshaling SARIF output: %v", err)
	}
	if err := json.Unmarshal(want, &wantDoc); err != nil {
		t.Fatalf("unmarshaling converter output: %v", err)
	}
	if !reflect.DeepEqual(gotDoc, wantDoc) {
		t.Errorf("single-suite SARIF differs from converter output:\ngot  = %s\nwant = %s", data, want)
	}
}

// assertEmptySARIF checks that data is a SARIF document with the converter's
// $schema and version and an empty, non-null runs array.
func assertEmptySARIF(t *testing.T, data []byte) {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("SARIF output is not valid JSON: %v (%q)", err, data)
	}
	if got := string(doc["runs"]); got != "[]" {
		t.Errorf("runs: got = %s, want = []", got)
	}
	want := standaloneSARIF(t, &EvaluationSuite{})
	var schema, version string
	if err := json.Unmarshal(doc["$schema"], &schema); err != nil {
		t.Fatalf("$schema: %v", err)
	}
	if err := json.Unmarshal(doc["version"], &version); err != nil {
		t.Fatalf("version: %v", err)
	}
	if schema != want.Schema {
		t.Errorf("$schema: got = %q, want = %q", schema, want.Schema)
	}
	if version != want.Version {
		t.Errorf("version: got = %q, want = %q", version, want.Version)
	}
}

func TestEvaluationOrchestrator_WriteResults_SARIF_NoSuites(t *testing.T) {
	assertEmptySARIF(t, writeSARIF(t, nil))
}

func TestMergeSARIF(t *testing.T) {
	t.Run("no documents", func(t *testing.T) {
		got, err := mergeSARIF(nil)
		if err != nil {
			t.Fatalf("mergeSARIF: unexpected error: %v", err)
		}
		assertEmptySARIF(t, got)
	})

	tests := []struct {
		name    string
		docs    [][]byte
		want    string
		wantErr bool
	}{
		{
			name: "runs concatenated in order with header from first document",
			docs: [][]byte{
				[]byte(`{"$schema":"s1","version":"2.1.0","runs":[{"tool":{"driver":{"name":"a"}}}]}`),
				[]byte(`{"$schema":"s2","version":"9.9.9","runs":[{"tool":{"driver":{"name":"b"}}},{"tool":{"driver":{"name":"c"}}}]}`),
			},
			want: `{"$schema":"s1","version":"2.1.0","runs":[{"tool":{"driver":{"name":"a"}}},{"tool":{"driver":{"name":"b"}}},{"tool":{"driver":{"name":"c"}}}]}`,
		},
		{
			name:    "invalid document",
			docs:    [][]byte{[]byte(`{"$schema":"s1","version":"2.1.0","runs":[]}`), []byte(`{not json`)},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mergeSARIF(tc.docs)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("mergeSARIF: got = nil error, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("mergeSARIF: unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("mergeSARIF:\ngot  = %s\nwant = %s", got, tc.want)
			}
		})
	}
}

// writeResultsFixture builds a minimal orchestrator with one suite, writes
// results to a temp directory, and returns the path to the produced file.
// It centralizes the boilerplate shared by the gemara and IncludePayload
// tests below.
func writeResultsFixture(t *testing.T, output string, includePayload bool, payload any) string {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "test-writeresults-")
	if err != nil {
		t.Fatalf("Failed to create temp directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	cfg := setBasicConfig()
	cfg.Output = output
	cfg.Write = true
	cfg.WriteDirectory = tmpDir
	cfg.IncludePayload = includePayload

	orchestrator := &EvaluationOrchestrator{
		ServiceName:   "test-service",
		PluginName:    "test-plugin",
		PluginUri:     "https://github.com/test/repo",
		PluginVersion: "1.0.0",
		Payload:       payload,
		config:        cfg,
	}
	orchestrator.Evaluation_Suites = []*EvaluationSuite{
		{
			CatalogId:     "test-catalog",
			EvaluationLog: createTestEvalLog(),
			config:        cfg,
		},
	}

	if err := orchestrator.WriteResults(); err != nil {
		t.Fatalf("WriteResults failed: %v", err)
	}

	// gemara output is written with a .yaml extension; everything else uses the
	// configured output name directly.
	ext := output
	if ext == "gemara" {
		ext = "yaml"
	}
	return filepath.Join(tmpDir, "test-service", "test-service."+ext)
}

func TestEvaluationOrchestrator_WriteResults_Gemara(t *testing.T) {
	t.Run("emits a list of EvaluationLog objects", func(t *testing.T) {
		resultPath := writeResultsFixture(t, "gemara", false, nil)

		data, err := os.ReadFile(resultPath)
		if err != nil {
			t.Fatalf("expected gemara output file at %s: %v", resultPath, err)
		}

		// Always-list shape: downstream consumers can range over the result
		// without first checking whether they got a mapping or a sequence.
		// Unmarshal into a generic list rather than []gemara.EvaluationLog so
		// the shape assertion does not depend on gemara's strict field
		// validation (which rejects unset enum defaults in test fixtures).
		var logs []map[string]any
		if err := yaml.Unmarshal(data, &logs); err != nil {
			t.Fatalf("gemara output is not a list: %v\noutput was:\n%s", err, data)
		}
		if len(logs) != 1 {
			t.Errorf("expected 1 EvaluationLog (one suite), got %d", len(logs))
		}
		// Verify it really is the gemara shape (has metadata + evaluations
		// at the top level of each entry) rather than the orchestrator envelope.
		if _, ok := logs[0]["metadata"]; !ok {
			t.Errorf("expected gemara EvaluationLog shape with 'metadata' key, got: %v", logs[0])
		}
		if _, ok := logs[0]["evaluations"]; !ok {
			t.Errorf("expected gemara EvaluationLog shape with 'evaluations' key, got: %v", logs[0])
		}

		// The gemara branch must not wrap output in the orchestrator envelope.
		if strings.Contains(string(data), "service-name") || strings.Contains(string(data), "plugin-name") {
			t.Errorf("gemara output should not contain orchestrator envelope fields, got:\n%s", data)
		}
	})

	t.Run("empty suite list still emits a list, not null", func(t *testing.T) {
		tmpDir, err := os.MkdirTemp("", "test-writeresults-")
		if err != nil {
			t.Fatalf("temp dir: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

		cfg := setBasicConfig()
		cfg.Output = "gemara"
		cfg.Write = true
		cfg.WriteDirectory = tmpDir

		orchestrator := &EvaluationOrchestrator{
			ServiceName: "test-service",
			PluginName:  "test-plugin",
			config:      cfg,
		}
		if err := orchestrator.WriteResults(); err != nil {
			t.Fatalf("WriteResults failed: %v", err)
		}

		data, err := os.ReadFile(filepath.Join(tmpDir, "test-service", "test-service.yaml"))
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		// Expect "[]" — a valid empty sequence — rather than null, so consumers
		// don't have to special-case the no-suites condition.
		if strings.TrimSpace(string(data)) != "[]" {
			t.Errorf("expected empty list output, got: %q", strings.TrimSpace(string(data)))
		}
	})
}

func TestEvaluationOrchestrator_StampEvaluationLog(t *testing.T) {
	newOrchestrator := func() *EvaluationOrchestrator {
		return &EvaluationOrchestrator{
			ServiceName:   "test-service",
			PluginName:    "test-plugin",
			PluginUri:     "https://github.com/test/repo",
			PluginVersion: "1.0.0",
			config:        setBasicConfig(),
		}
	}

	t.Run("populates self-describing metadata, result, and default target", func(t *testing.T) {
		orchestrator := newOrchestrator()
		suite := &EvaluationSuite{CatalogId: "test-catalog", Result: gemara.Passed}

		orchestrator.stampEvaluationLog(suite)

		m := suite.EvaluationLog.Metadata
		if m.Id != "test-service_test-catalog" {
			t.Errorf("expected stable metadata id, got %q", m.Id)
		}
		if m.Type != gemara.EvaluationLogArtifact {
			t.Errorf("expected artifact type EvaluationLog, got %v", m.Type)
		}
		if m.GemaraVersion != gemara.SchemaVersion {
			t.Errorf("expected gemara-version %q, got %q", gemara.SchemaVersion, m.GemaraVersion)
		}
		if _, err := time.Parse(time.RFC3339, string(m.Date)); err != nil {
			t.Errorf("expected RFC3339 metadata date, got %q: %v", m.Date, err)
		}
		if m.Description == "" || strings.Contains(m.Description, "corrupted-state") {
			t.Errorf("expected description without corruption marker, got %q", m.Description)
		}
		if m.Author.Name != "test-plugin" || m.Author.Uri != "https://github.com/test/repo" || m.Author.Version != "1.0.0" {
			t.Errorf("expected plugin provenance in author, got %+v", m.Author)
		}
		if m.Author.Id != "test-plugin" || m.Author.Type != gemara.Software {
			t.Errorf("expected valid author id and type, got %+v", m.Author)
		}
		if suite.EvaluationLog.Result != gemara.Passed {
			t.Errorf("expected log result to mirror suite result, got %v", suite.EvaluationLog.Result)
		}
		target := suite.EvaluationLog.Target
		if target.Id != "test-service" || target.Name != "test-service" || target.Type != gemara.Software {
			t.Errorf("expected default target from service name, got %+v", target)
		}
	})

	t.Run("author id uses the publish coordinate when Publisher is set", func(t *testing.T) {
		orchestrator := newOrchestrator()
		orchestrator.Publisher = "test-org"
		suite := &EvaluationSuite{CatalogId: "test-catalog"}

		orchestrator.stampEvaluationLog(suite)

		if got := suite.EvaluationLog.Metadata.Author.Id; got != "test-org/test-plugin" {
			t.Errorf("expected publish coordinate as author id, got %q", got)
		}
	})

	t.Run("marks corrupted state in the description", func(t *testing.T) {
		orchestrator := newOrchestrator()
		suite := &EvaluationSuite{CatalogId: "test-catalog", CorruptedState: true}

		orchestrator.stampEvaluationLog(suite)

		if !strings.Contains(suite.EvaluationLog.Metadata.Description, "corrupted-state: true") {
			t.Errorf("expected corruption marker in description, got %q", suite.EvaluationLog.Metadata.Description)
		}
	})

	t.Run("target builder is used with empty fields backfilled", func(t *testing.T) {
		orchestrator := newOrchestrator()
		orchestrator.AddTargetBuilder(func(cfg *config.Config) gemara.Resource {
			return gemara.Resource{
				Id:  "github.com/test-owner/test-repo",
				Uri: "https://github.com/test-owner/test-repo",
			}
		})
		suite := &EvaluationSuite{CatalogId: "test-catalog"}

		orchestrator.stampEvaluationLog(suite)

		target := suite.EvaluationLog.Target
		if target.Id != "github.com/test-owner/test-repo" {
			t.Errorf("expected builder-provided target id, got %q", target.Id)
		}
		if target.Uri != "https://github.com/test-owner/test-repo" {
			t.Errorf("expected builder-provided target uri, got %q", target.Uri)
		}
		if target.Name != "test-service" {
			t.Errorf("expected empty target name backfilled from service name, got %q", target.Name)
		}
		if target.Type != gemara.Software {
			t.Errorf("expected empty target type backfilled, got %v", target.Type)
		}
	})
}

func TestEvaluationOrchestrator_WriteResults_IncludePayload(t *testing.T) {
	type orchestratorOutput struct {
		Payload any `yaml:"payload"`
	}

	largePayload := map[string]any{"trace": "details", "size": "large"}

	t.Run("payload is omitted by default", func(t *testing.T) {
		resultPath := writeResultsFixture(t, "yaml", false, largePayload)

		data, err := os.ReadFile(resultPath)
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		if strings.Contains(string(data), "payload:") {
			t.Errorf("payload should be omitted by default, but found 'payload:' in output:\n%s", data)
		}
	})

	t.Run("payload is included when IncludePayload is true", func(t *testing.T) {
		resultPath := writeResultsFixture(t, "yaml", true, largePayload)

		data, err := os.ReadFile(resultPath)
		if err != nil {
			t.Fatalf("read output: %v", err)
		}
		var out orchestratorOutput
		if err := yaml.Unmarshal(data, &out); err != nil {
			t.Fatalf("unmarshal output: %v", err)
		}
		if out.Payload == nil {
			t.Errorf("payload should be present when IncludePayload=true, got nil in output:\n%s", data)
		}
	})

	// The plugin scaffold puts *config.Config in the payload, and config vars
	// carry credentials such as a GitHub token. Results files get shared and
	// published, so the vars must never reach them.
	for _, output := range []string{"yaml", "json"} {
		t.Run("config vars are never written with the payload as "+output, func(t *testing.T) {
			const secret = "SECRET-PROBE-xyz"
			payload := struct {
				Config *config.Config
				Owner  string
			}{
				Config: &config.Config{
					ServiceName: "test-service",
					Vars:        map[string]any{"token": secret, "ai_api_key": secret},
				},
				Owner: "acme",
			}

			resultPath := writeResultsFixture(t, output, true, payload)

			data, err := os.ReadFile(resultPath)
			if err != nil {
				t.Fatalf("read output: %v", err)
			}
			if strings.Contains(string(data), secret) {
				t.Errorf("config vars leaked into %s results:\n%s", output, data)
			}
			if !strings.Contains(string(data), "acme") {
				t.Errorf("the rest of the payload should still be written, got:\n%s", data)
			}
		})
	}

	t.Run("orchestrator Payload is restored after WriteResults", func(t *testing.T) {
		// Verifies the snapshot-and-restore: calling WriteResults must not
		// permanently mutate v.Payload, so repeated calls and post-write
		// inspection behave consistently.
		tmpDir, err := os.MkdirTemp("", "test-writeresults-")
		if err != nil {
			t.Fatalf("temp dir: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

		cfg := setBasicConfig()
		cfg.Output = "yaml"
		cfg.Write = true
		cfg.WriteDirectory = tmpDir
		cfg.IncludePayload = false

		orchestrator := &EvaluationOrchestrator{
			ServiceName: "test-service",
			PluginName:  "test-plugin",
			Payload:     largePayload,
			config:      cfg,
		}
		orchestrator.Evaluation_Suites = []*EvaluationSuite{
			{CatalogId: "test-catalog", EvaluationLog: createTestEvalLog(), config: cfg},
		}

		if err := orchestrator.WriteResults(); err != nil {
			t.Fatalf("WriteResults failed: %v", err)
		}
		if orchestrator.Payload == nil {
			t.Errorf("WriteResults must not permanently null out Payload; second-call inspections would be wrong")
		}
	})
}

// A suite that cannot run must not report a passing run. Mobilize logs the
// error rather than returning it, so the outcome has to live on the suite.
func TestMobilize_SuiteThatCannotRunFailsTheRun(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Policy.ControlCatalogs = []string{"CCC.ObjStor"}
	orchestrator := &EvaluationOrchestrator{
		ServiceName: "test-service",
		PluginName:  "test-plugin",
		config:      cfg,
		// No steps: Evaluate fails with NO_ASSESSMENT_STEPS_PROVIDED before it
		// assesses anything, so the suite's own Result is never set by the run.
		possibleSuites: []*EvaluationSuite{
			{CatalogId: "CCC.ObjStor", catalog: getTestCatalogWithRequirements(), config: cfg},
		},
	}
	err := orchestrator.Mobilize()
	if err != nil {
		t.Fatalf("Mobilize reports a failed suite through the results, not an error: %v", err)
	}
	if len(orchestrator.Evaluation_Suites) != 1 || orchestrator.Evaluation_Suites[0].Result != gemara.Unknown {
		t.Fatalf("suite result = %v, want Unknown", orchestrator.Evaluation_Suites)
	}
	if got := ExitCodeFor(orchestrator, err); got != shared.TestFail {
		t.Errorf("exit code = %d, want TestFail (%d)", got, shared.TestFail)
	}
}

func TestLoadPayload_DeduplicatesOrchestratorAndSuiteLoader(t *testing.T) {
	callCount := 0
	sharedLoader := func(cfg *config.Config) (any, error) {
		callCount++
		return "shared-data", nil
	}

	orchestrator := &EvaluationOrchestrator{
		possibleSuites: []*EvaluationSuite{
			{CatalogId: "suite-1"},
			{CatalogId: "suite-2", loader: sharedLoader},
		},
	}
	orchestrator.AddLoader(sharedLoader)

	if err := orchestrator.loadPayload(); err != nil {
		t.Fatalf("unexpected error from loadPayload: %v", err)
	}

	if callCount != 1 {
		t.Errorf("expected sharedLoader to be called once, got %d", callCount)
	}
	if orchestrator.Payload != "shared-data" {
		t.Errorf("expected orchestrator.Payload to be 'shared-data', got %v", orchestrator.Payload)
	}
	if orchestrator.possibleSuites[0].payload != "shared-data" {
		t.Errorf("expected suite-1 payload to be 'shared-data', got %v", orchestrator.possibleSuites[0].payload)
	}
	if orchestrator.possibleSuites[1].payload != "shared-data" {
		t.Errorf("expected suite-2 payload to be 'shared-data', got %v", orchestrator.possibleSuites[1].payload)
	}
}

func TestLoadPayload_DeduplicatesAcrossSuites(t *testing.T) {
	callCount := 0
	customLoader := func(cfg *config.Config) (any, error) {
		callCount++
		return "custom-data", nil
	}

	orchestrator := &EvaluationOrchestrator{
		possibleSuites: []*EvaluationSuite{
			{CatalogId: "suite-1", loader: customLoader},
			{CatalogId: "suite-2", loader: customLoader},
			{CatalogId: "suite-3", loader: customLoader},
		},
	}

	if err := orchestrator.loadPayload(); err != nil {
		t.Fatalf("unexpected error from loadPayload: %v", err)
	}

	if callCount != 1 {
		t.Errorf("expected customLoader to be called once across 3 suites, got %d", callCount)
	}
	for i, suite := range orchestrator.possibleSuites {
		if suite.payload != "custom-data" {
			t.Errorf("expected suite %d payload to be 'custom-data', got %v", i+1, suite.payload)
		}
	}
}

func TestLoadPayload_DistinctLoadersExecutedIndependently(t *testing.T) {
	countA := 0
	loaderA := func(cfg *config.Config) (any, error) {
		countA++
		return "payload-A", nil
	}
	countB := 0
	loaderB := func(cfg *config.Config) (any, error) {
		countB++
		return "payload-B", nil
	}

	orchestrator := &EvaluationOrchestrator{
		possibleSuites: []*EvaluationSuite{
			{CatalogId: "suite-A1", loader: loaderA},
			{CatalogId: "suite-A2", loader: loaderA},
			{CatalogId: "suite-B1", loader: loaderB},
		},
	}

	if err := orchestrator.loadPayload(); err != nil {
		t.Fatalf("unexpected error from loadPayload: %v", err)
	}

	if countA != 1 {
		t.Errorf("expected loaderA to be called 1 time, got %d", countA)
	}
	if countB != 1 {
		t.Errorf("expected loaderB to be called 1 time, got %d", countB)
	}
	if orchestrator.possibleSuites[0].payload != "payload-A" || orchestrator.possibleSuites[1].payload != "payload-A" {
		t.Errorf("expected suite-A1 and suite-A2 to have 'payload-A'")
	}
	if orchestrator.possibleSuites[2].payload != "payload-B" {
		t.Errorf("expected suite-B1 to have 'payload-B'")
	}
}

func TestLoadPayload_ErrorPropagates(t *testing.T) {
	expectedErr := errors.New("loader failed")
	failingLoader := func(cfg *config.Config) (any, error) {
		return nil, expectedErr
	}

	t.Run("orchestrator loader error", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{}
		orchestrator.AddLoader(failingLoader)
		err := orchestrator.loadPayload()
		if !errors.Is(err, expectedErr) {
			t.Errorf("expected error %v, got %v", expectedErr, err)
		}
	})

	t.Run("suite loader error", func(t *testing.T) {
		orchestrator := &EvaluationOrchestrator{
			possibleSuites: []*EvaluationSuite{
				{CatalogId: "suite-1", loader: failingLoader},
			},
		}
		err := orchestrator.loadPayload()
		if !errors.Is(err, expectedErr) {
			t.Errorf("expected error %v, got %v", expectedErr, err)
		}
	})
}

func TestBenchmark_APICallReporter_DeduplicatedPayloadDoesNotDoubleCount(t *testing.T) {
	callCount := 0
	countingLoader := func(_ *config.Config) (any, error) {
		callCount++
		return &countingPayload{calls: 7}, nil
	}

	orchestrator := &EvaluationOrchestrator{
		possibleSuites: []*EvaluationSuite{
			{CatalogId: "suite-1", loader: countingLoader},
			{CatalogId: "suite-2", loader: countingLoader},
		},
	}
	orchestrator.AddLoader(countingLoader)

	if err := orchestrator.loadPayload(); err != nil {
		t.Fatalf("loadPayload failed: %v", err)
	}

	if callCount != 1 {
		t.Fatalf("expected countingLoader to be called once, got %d", callCount)
	}

	calls, ok := orchestrator.apiCallsReported()
	if !ok {
		t.Fatal("expected apiCallsReported to return true")
	}
	if calls != 7 {
		t.Errorf("expected total api calls to be 7, got %d (double counting occurred)", calls)
	}
}

func TestEvaluationOrchestrator_WriteResults_SARIFConversionError(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	cfg := setBasicConfig()
	cfg.Output = "sarif"
	cfg.Write = true
	cfg.WriteDirectory = tmpDir

	orchestrator := &EvaluationOrchestrator{
		ServiceName: "test-service",
		PluginName:  "test-plugin",
		config:      cfg,
		Evaluation_Suites: []*EvaluationSuite{{
			CatalogId:     "failing-catalog",
			EvaluationLog: createTestEvalLog(),
			config:        cfg,
		}},
		sarifConverter: func(gemara.EvaluationLog, *gemara.ControlCatalog) ([]byte, error) {
			return nil, errors.New("conversion boom")
		},
	}

	err := orchestrator.WriteResults()
	if err == nil {
		t.Fatal("WriteResults: got nil error, want error from SARIF conversion")
	}
	for _, want := range []string{"wr27", "failing-catalog", "conversion boom"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("WriteResults error: got %q, want it to contain %q", err.Error(), want)
		}
	}

	outPath := filepath.Join(tmpDir, "test-service", "test-service.sarif")
	if _, statErr := os.Stat(outPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("SARIF file %s: got stat error %v, want file to not exist", outPath, statErr)
	}
}

func TestEvaluationOrchestrator_Mobilize_HaltsOnCorruptedState(t *testing.T) {
	t.Run("halts and returns InternalError when RevertAll fails after passing assessments", func(t *testing.T) {
		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Invasive = true
		cfg.Policy.ControlCatalogs = []string{"catalog-1", "catalog-2"}

		cm := &ChangeManager{}
		cm.AddChange("failing-revert", Change{
			TargetName:  "test-target",
			Description: "change that fails to revert",
			applyFunc:   func(any) (any, error) { return "applied", nil },
			revertFunc:  func(any) error { return errors.New("revert failed") },
		})

		secondSuiteRan := false
		suite1 := &EvaluationSuite{
			CatalogId: "catalog-1",
			catalog:   getTestCatalogWithID("catalog-1"),
			config:    cfg,
			steps: map[string][]gemara.AssessmentStep{
				"CCC.Core.C01.TR01": {
					func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
						ok, _ := cm.Apply("failing-revert", "test-target", nil)
						if !ok {
							return gemara.Failed, "apply failed", gemara.High
						}
						return gemara.Passed, "passed with invasive change", gemara.High
					},
				},
			},
		}
		suite1.AddChangeManager(cm)

		suite2 := &EvaluationSuite{
			CatalogId: "catalog-2",
			catalog:   getTestCatalogWithID("catalog-2"),
			config:    cfg,
			steps: map[string][]gemara.AssessmentStep{
				"CCC.Core.C01.TR01": {
					func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
						secondSuiteRan = true
						return gemara.Passed, "should not run after corruption", gemara.High
					},
				},
			},
		}

		orchestrator := &EvaluationOrchestrator{
			ServiceName:    "test-service",
			PluginName:     "test-plugin",
			config:         cfg,
			possibleSuites: []*EvaluationSuite{suite1, suite2},
		}

		err := orchestrator.Mobilize()
		if err == nil {
			t.Fatal("expected corruption error, got nil")
		}
		if !errors.Is(err, ErrRuntime) {
			t.Errorf("expected ErrRuntime, got %v", err)
		}
		if secondSuiteRan {
			t.Error("subsequent suite executed after corruption")
		}
		if len(orchestrator.Evaluation_Suites) != 1 {
			t.Errorf("expected 1 executed suite, got %d", len(orchestrator.Evaluation_Suites))
		}
		if !suite1.CorruptedState {
			t.Error("expected corrupted state")
		}
		if suite1.Result != gemara.Passed {
			t.Errorf("expected suite1.Result to remain %v, got %v", gemara.Passed, suite1.Result)
		}
		if got := ExitCodeFor(orchestrator, err); got != shared.InternalError {
			t.Errorf("expected InternalError (%d), got %d", shared.InternalError, got)
		}
	})

	t.Run("halts immediately when Apply fails and marks ChangeManager corrupted", func(t *testing.T) {
		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Invasive = true
		cfg.Policy.ControlCatalogs = []string{"catalog-1", "catalog-2"}

		cm := &ChangeManager{}
		cm.AddChange("failing-apply", Change{
			TargetName:  "test-target",
			Description: "change that fails to apply",
			applyFunc:   func(any) (any, error) { return nil, errors.New("apply failed") },
			revertFunc:  func(any) error { return nil },
		})

		secondSuiteRan := false
		suite1 := &EvaluationSuite{
			CatalogId: "catalog-1",
			catalog:   getTestCatalogWithID("catalog-1"),
			config:    cfg,
			steps: map[string][]gemara.AssessmentStep{
				"CCC.Core.C01.TR01": {
					func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
						cm.Apply("failing-apply", "test-target", nil)
						return gemara.Failed, "apply failed and corrupted state", gemara.High
					},
				},
			},
		}
		suite1.AddChangeManager(cm)

		suite2 := &EvaluationSuite{
			CatalogId: "catalog-2",
			catalog:   getTestCatalogWithID("catalog-2"),
			config:    cfg,
			steps: map[string][]gemara.AssessmentStep{
				"CCC.Core.C01.TR01": {
					func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
						secondSuiteRan = true
						return gemara.Passed, "should not run after corruption", gemara.High
					},
				},
			},
		}

		orchestrator := &EvaluationOrchestrator{
			ServiceName:    "test-service",
			PluginName:     "test-plugin",
			config:         cfg,
			possibleSuites: []*EvaluationSuite{suite1, suite2},
		}

		err := orchestrator.Mobilize()
		if err == nil {
			t.Fatal("expected corruption error, got nil")
		}
		if !errors.Is(err, ErrRuntime) {
			t.Errorf("expected ErrRuntime, got %v", err)
		}
		if secondSuiteRan {
			t.Error("subsequent suite executed after corruption")
		}
		if len(orchestrator.Evaluation_Suites) != 1 {
			t.Errorf("expected 1 executed suite, got %d", len(orchestrator.Evaluation_Suites))
		}
		if !suite1.CorruptedState {
			t.Error("expected corrupted state")
		}
		if suite1.Result != gemara.Failed {
			t.Errorf("expected suite1.Result to remain %v, got %v", gemara.Failed, suite1.Result)
		}
		if got := ExitCodeFor(orchestrator, err); got != shared.InternalError {
			t.Errorf("expected InternalError (%d), got %d", shared.InternalError, got)
		}
	})

	t.Run("writes results with corrupted-state marker and benchmark before returning corruption error", func(t *testing.T) {
		tmpDir := t.TempDir()
		cfg := setBasicConfig()
		cfg.Write = true
		cfg.Output = "yaml"
		cfg.WriteDirectory = tmpDir
		cfg.Invasive = true
		cfg.Benchmark = true
		cfg.Policy.ControlCatalogs = []string{"catalog-1", "catalog-2"}

		cm := &ChangeManager{}
		cm.AddChange("failing-revert", Change{
			TargetName:  "test-target",
			Description: "change that fails to revert",
			applyFunc:   func(any) (any, error) { return "applied", nil },
			revertFunc:  func(any) error { return errors.New("revert failed") },
		})

		suite1 := &EvaluationSuite{
			CatalogId: "catalog-1",
			catalog:   getTestCatalogWithID("catalog-1"),
			config:    cfg,
			steps: map[string][]gemara.AssessmentStep{
				"CCC.Core.C01.TR01": {
					func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
						cm.Apply("failing-revert", "test-target", nil)
						return gemara.Passed, "passed before revert failed", gemara.High
					},
				},
			},
		}
		suite1.AddChangeManager(cm)

		suite2 := &EvaluationSuite{
			CatalogId: "catalog-2",
			catalog:   getTestCatalogWithID("catalog-2"),
			config:    cfg,
			steps:     createPassingStepsMap(),
		}

		orchestrator := &EvaluationOrchestrator{
			ServiceName:    "test-service",
			PluginName:     "test-plugin",
			config:         cfg,
			possibleSuites: []*EvaluationSuite{suite1, suite2},
		}

		err := orchestrator.Mobilize()
		if err == nil {
			t.Fatal("expected corruption error, got nil")
		}
		if !errors.Is(err, ErrRuntime) {
			t.Errorf("expected ErrRuntime, got %v", err)
		}

		resultsPath := filepath.Join(tmpDir, "test-service", "test-service.yaml")
		data, readErr := os.ReadFile(resultsPath)
		if readErr != nil {
			t.Fatalf("expected results file %s to be written, got error: %v", resultsPath, readErr)
		}
		if !strings.Contains(string(data), "corrupted-state: true") {
			t.Errorf("expected results file to contain 'corrupted-state: true', got:\n%s", string(data))
		}

		benchPath := filepath.Join(tmpDir, "test-service", BenchmarkFileName)
		if _, statErr := os.Stat(benchPath); statErr != nil {
			t.Errorf("expected benchmark report %s to be written, got: %v", benchPath, statErr)
		}
	})
}
