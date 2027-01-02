package pluginkit

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	"github.com/hashicorp/go-hclog"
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

func TestEvaluationOrchestrator_Mobilize_NoControlCatalogs(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Policy.ControlCatalogs = nil

	orchestrator := &EvaluationOrchestrator{
		ServiceName: "test-service",
		PluginName:  "test-plugin",
		config:      cfg,
	}

	err := orchestrator.Mobilize()
	if err == nil {
		t.Fatal("Expected error when no control catalogs are configured")
	}
	if strings.Contains(err.Error(), "<nil>") {
		t.Fatalf("error formatted a nil cause: %v", err)
	}
	if !strings.Contains(err.Error(), "no control catalogs configured") || !strings.Contains(err.Error(), "mob20") {
		t.Errorf("error = %v, want descriptive mob20 cause", err)
	}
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
		// The suite that ran, then the requested catalog that matched nothing,
		// recorded as Not Run.
		suites := orchestrator.Evaluation_Suites
		if len(suites) != 2 {
			t.Fatalf("Expected the executed suite and the skipped one, got %d suites", len(suites))
		}
		if suites[0].CatalogId != "CCC.ObjStor" || suites[0].Result == gemara.NotRun {
			t.Errorf("Expected CCC.ObjStor to have run, got %s %s", suites[0].CatalogId, suites[0].Result)
		}
		if suites[1].CatalogId != "nonexistent-catalog" || suites[1].Result != gemara.NotRun {
			t.Errorf("Expected nonexistent-catalog recorded as Not Run, got %s %s", suites[1].CatalogId, suites[1].Result)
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
		_ = getImportedControls(primary, refs)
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

	// gemara output is written with a .yaml extension, junit with .xml and
	// markdown with .md; everything else uses the configured output name directly.
	ext := output
	switch ext {
	case "gemara":
		ext = "yaml"
	case "junit":
		ext = "xml"
	case "markdown":
		ext = "md"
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

	t.Run("declares the evaluated catalog in mapping-references", func(t *testing.T) {
		orchestrator := newOrchestrator()
		catalog := &gemara.ControlCatalog{
			Title:    "Test Catalog",
			Metadata: gemara.Metadata{Id: "test-catalog", Version: "2026.08"},
		}
		suite := &EvaluationSuite{CatalogId: "test-catalog", catalog: catalog}

		orchestrator.stampEvaluationLog(suite)

		want := []gemara.MappingReference{{Id: "test-catalog", Title: "Test Catalog", Version: "2026.08"}}
		if got := suite.EvaluationLog.Metadata.MappingReferences; !reflect.DeepEqual(got, want) {
			t.Errorf("expected mapping-references %+v, got %+v", want, got)
		}
	})

	t.Run("uses the catalog id as title when the catalog has none", func(t *testing.T) {
		orchestrator := newOrchestrator()
		catalog := &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: "old-catalog", Version: "2026.02"}}
		suite := &EvaluationSuite{CatalogId: "old-catalog", catalog: catalog}

		orchestrator.stampEvaluationLog(suite)

		refs := suite.EvaluationLog.Metadata.MappingReferences
		if len(refs) != 1 || refs[0].Title != "old-catalog" {
			t.Errorf("expected catalog id as title, got %+v", refs)
		}
	})

	t.Run("takes the version from a grc.store coordinate when metadata has none", func(t *testing.T) {
		orchestrator := newOrchestrator()
		catalog := &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: "osps-baseline"}}
		suite := &EvaluationSuite{CatalogId: "openssf/osps-baseline@v2026.08.28", catalog: catalog}

		orchestrator.stampEvaluationLog(suite)

		refs := suite.EvaluationLog.Metadata.MappingReferences
		if len(refs) != 1 || refs[0].Version != "v2026.08.28" {
			t.Errorf("expected the coordinate's version, got %+v", refs)
		}
	})

	t.Run("leaves the version empty for an embedded catalog without one", func(t *testing.T) {
		orchestrator := newOrchestrator()
		catalog := &gemara.ControlCatalog{Metadata: gemara.Metadata{Id: "embedded-catalog"}}
		suite := &EvaluationSuite{CatalogId: "embedded-catalog", catalog: catalog}

		orchestrator.stampEvaluationLog(suite)

		refs := suite.EvaluationLog.Metadata.MappingReferences
		if len(refs) != 1 || refs[0].Version != "" {
			t.Errorf("expected an empty version, got %+v", refs)
		}
	})

	t.Run("adds no mapping-references when there is no catalog", func(t *testing.T) {
		orchestrator := newOrchestrator()
		suite := &EvaluationSuite{CatalogId: "test-catalog"}

		orchestrator.stampEvaluationLog(suite)

		if refs := suite.EvaluationLog.Metadata.MappingReferences; len(refs) != 0 {
			t.Errorf("expected no mapping-references, got %+v", refs)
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

// unencodablePayload is shaped like a plugin payload that keeps its API
// client in an exported field. Neither encoder can write a func, so the
// client cannot be written as json or yaml.
type unencodablePayload struct {
	Client *http.Client
	Hook   func()
	Owner  string
}

// writeUnencodable writes results with an unencodable payload included and
// returns the orchestrator, the results file, the log and the WriteResults
// error.
func writeUnencodable(t *testing.T, output string) (*EvaluationOrchestrator, string, string, error) {
	t.Helper()
	tmpDir := t.TempDir()
	var log bytes.Buffer
	cfg := setBasicConfig()
	cfg.Output = output
	cfg.Write = true
	cfg.WriteDirectory = tmpDir
	cfg.IncludePayload = true
	cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})

	payload := &unencodablePayload{Client: &http.Client{}, Hook: func() {}, Owner: "acme"}
	orchestrator := &EvaluationOrchestrator{
		ServiceName: "test-service",
		PluginName:  "test-plugin",
		Payload:     payload,
		config:      cfg,
	}
	orchestrator.Evaluation_Suites = []*EvaluationSuite{
		{CatalogId: "test-catalog", EvaluationLog: createTestEvalLog(), config: cfg},
	}
	err := orchestrator.WriteResults()
	return orchestrator, filepath.Join(tmpDir, "test-service", "test-service."+output), log.String(), err
}

// A payload the encoder cannot write used to fail WriteResults, so the run
// lost every result and exited with InternalError even when all its controls
// passed.
func TestEvaluationOrchestrator_WriteResults_UnencodablePayload(t *testing.T) {
	for _, output := range []string{"json", "yaml"} {
		t.Run("results are written without the payload as "+output, func(t *testing.T) {
			orchestrator, resultPath, log, err := writeUnencodable(t, output)
			if err != nil {
				t.Fatalf("WriteResults failed: %v", err)
			}

			data, err := os.ReadFile(resultPath)
			if err != nil {
				t.Fatalf("expected results at %s: %v", resultPath, err)
			}
			if !strings.Contains(string(data), "test-catalog") {
				t.Errorf("results should hold the evaluation suites, got:\n%s", data)
			}
			if strings.Contains(string(data), "acme") || strings.Contains(string(data), "payload") {
				t.Errorf("the payload should be left out, got:\n%s", data)
			}
			if !strings.Contains(log, "payload cannot be written") {
				t.Errorf("leaving the payload out should be logged at error level, got log:\n%s", log)
			}
			if _, ok := orchestrator.Payload.(*unencodablePayload); !ok {
				t.Errorf("Payload should be restored after WriteResults, got %T", orchestrator.Payload)
			}
		})
	}

	t.Run("a payload that can be written is not logged", func(t *testing.T) {
		var log bytes.Buffer
		v := &EvaluationOrchestrator{Payload: map[string]string{"owner": "acme"}, config: setBasicConfig()}
		v.config.Logger = hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})

		data, err := v.marshalEnvelope(json.Marshal)
		if err != nil {
			t.Fatalf("marshalEnvelope failed: %v", err)
		}
		if !strings.Contains(string(data), "acme") {
			t.Errorf("an encodable payload should be included, got %s", data)
		}
		if log.Len() != 0 {
			t.Errorf("nothing should be logged, got:\n%s", log.String())
		}
	})

	t.Run("an envelope that cannot be written without the payload is still an error", func(t *testing.T) {
		payload := &unencodablePayload{Owner: "acme"}
		v := &EvaluationOrchestrator{Payload: payload, config: setBasicConfig()}
		calls := 0
		failing := func(any) ([]byte, error) {
			calls++
			return nil, errors.New("encoder broken")
		}

		data, err := v.marshalEnvelope(failing)
		if err == nil || data != nil {
			t.Fatalf("marshalEnvelope = %q, %v; want the encoder's error", data, err)
		}
		if calls != 2 {
			t.Errorf("encoder called %d times, want 2 (with and without the payload)", calls)
		}
		if v.Payload != payload {
			t.Errorf("Payload should be restored, got %v", v.Payload)
		}
	})

	t.Run("an error without a payload is returned as is", func(t *testing.T) {
		v := &EvaluationOrchestrator{config: setBasicConfig()}
		calls := 0
		_, err := v.marshalEnvelope(func(any) ([]byte, error) {
			calls++
			return nil, errors.New("encoder broken")
		})
		if err == nil || calls != 1 {
			t.Errorf("err = %v after %d calls, want the encoder's error after 1", err, calls)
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

func TestLoadPayload_SuiteLoaderRunsEvenWhenOrchestratorUsesIt(t *testing.T) {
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

	if err := orchestrator.loadPayload(orchestrator.possibleSuites); err != nil {
		t.Fatalf("unexpected error from loadPayload: %v", err)
	}

	if callCount != 2 {
		t.Errorf("expected sharedLoader to be called twice, got %d", callCount)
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

func TestLoadPayload_SharedLoaderRunsOncePerSuite(t *testing.T) {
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

	if err := orchestrator.loadPayload(orchestrator.possibleSuites); err != nil {
		t.Fatalf("unexpected error from loadPayload: %v", err)
	}

	if callCount != 3 {
		t.Errorf("expected customLoader to be called once per suite, 3 times, got %d", callCount)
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

	if err := orchestrator.loadPayload(orchestrator.possibleSuites); err != nil {
		t.Fatalf("unexpected error from loadPayload: %v", err)
	}

	if countA != 2 {
		t.Errorf("expected loaderA to be called 2 times, got %d", countA)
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

// repoLoader loads one repository. A plugin passes its Load method as the
// DataLoader, one value per repository, so every loader shares Load's code.
type repoLoader struct {
	name  string
	calls int
}

func (r *repoLoader) Load(*config.Config) (any, error) {
	r.calls++
	return r.name, nil
}

// loaderFor builds a loader for one name. It is not inlined, so every loader
// it returns shares one function literal's code.
//
//go:noinline
func loaderFor(name string, calls *int) DataLoader {
	return func(*config.Config) (any, error) {
		*calls++
		return name, nil
	}
}

// Loaders that share code but not captured state each load their own payload.
func TestLoadPayload_LoadersSharingCodeLoadSeparately(t *testing.T) {
	repoA, repoB := &repoLoader{name: "repo-a"}, &repoLoader{name: "repo-b"}
	var helperCalls, loopCalls int
	var loop []DataLoader
	for _, name := range []string{"loop-a", "loop-b"} {
		loop = append(loop, func(*config.Config) (any, error) {
			loopCalls++
			return name, nil
		})
	}
	for _, tc := range []struct {
		name   string
		a, b   DataLoader
		wantA  string
		wantB  string
		called func() int
	}{
		{"method values", repoA.Load, repoB.Load, "repo-a", "repo-b", func() int { return repoA.calls + repoB.calls }},
		{"closures from a helper", loaderFor("helper-a", &helperCalls), loaderFor("helper-b", &helperCalls), "helper-a", "helper-b", func() int { return helperCalls }},
		{"closures in a loop", loop[0], loop[1], "loop-a", "loop-b", func() int { return loopCalls }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &EvaluationOrchestrator{possibleSuites: []*EvaluationSuite{
				{CatalogId: "suite-A", loader: tc.a},
				{CatalogId: "suite-B", loader: tc.b},
			}}
			if err := o.loadPayload(o.possibleSuites); err != nil {
				t.Fatalf("loadPayload: %v", err)
			}
			if got := o.possibleSuites[0].payload; got != tc.wantA {
				t.Errorf("suite-A payload = %v, want %s", got, tc.wantA)
			}
			if got := o.possibleSuites[1].payload; got != tc.wantB {
				t.Errorf("suite-B payload = %v, want %s", got, tc.wantB)
			}
			if got := tc.called(); got != 2 {
				t.Errorf("loaders ran %d times, want 2", got)
			}
		})
	}

	t.Run("orchestrator and suite method values", func(t *testing.T) {
		repoA, repoB := &repoLoader{name: "repo-a"}, &repoLoader{name: "repo-b"}
		o := &EvaluationOrchestrator{loader: repoA.Load, possibleSuites: []*EvaluationSuite{
			{CatalogId: "suite-B", loader: repoB.Load},
		}}
		if err := o.loadPayload(o.possibleSuites); err != nil {
			t.Fatalf("loadPayload: %v", err)
		}
		if o.Payload != "repo-a" || o.possibleSuites[0].payload != "repo-b" {
			t.Errorf("orchestrator payload = %v, suite-B payload = %v; want repo-a, repo-b", o.Payload, o.possibleSuites[0].payload)
		}
	})
}

var sharedLoaderCalls int

func loadShared(*config.Config) (any, error) {
	sharedLoaderCalls++
	return "shared", nil
}

// One loader passed to AddLoader and to several suites runs once for the
// orchestrator and once for each suite that has it, whether it is a
// top-level function or a method value kept in a variable.
func TestLoadPayload_ReusedLoaderLoadsOncePerSuite(t *testing.T) {
	repo := &repoLoader{name: "repo"}
	method := DataLoader(repo.Load)
	sharedLoaderCalls = 0
	for _, tc := range []struct {
		name   string
		loader DataLoader
		want   string
		called func() int
	}{
		{"top-level function", loadShared, "shared", func() int { return sharedLoaderCalls }},
		{"method value", method, "repo", func() int { return repo.calls }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &EvaluationOrchestrator{loader: tc.loader, possibleSuites: []*EvaluationSuite{
				{CatalogId: "suite-1", loader: tc.loader},
				{CatalogId: "suite-2", loader: tc.loader},
				{CatalogId: "suite-3"},
			}}
			if err := o.loadPayload(o.possibleSuites); err != nil {
				t.Fatalf("loadPayload: %v", err)
			}
			if got := tc.called(); got != 3 {
				t.Errorf("loader ran %d times, want 3", got)
			}
			for _, suite := range o.possibleSuites {
				if suite.payload != tc.want {
					t.Errorf("%s payload = %v, want %s", suite.CatalogId, suite.payload, tc.want)
				}
			}
		})
	}
}

// Each catalog's steps judge the data its own loader returned, so one
// repository's result never describes another repository.
func TestMobilize_EachSuiteJudgesItsOwnLoadersData(t *testing.T) {
	cfg := setBasicConfig()
	cfg.Write = false
	cfg.Policy.ControlCatalogs = []string{"cat-a", "cat-b"}
	expect := func(want string) gemara.AssessmentStep {
		return func(payload any) (gemara.Result, string, gemara.ConfidenceLevel) {
			if payload != want {
				return gemara.Failed, fmt.Sprintf("judged %v instead of %s", payload, want), gemara.High
			}
			return gemara.Passed, "judged " + want, gemara.High
		}
	}
	repoA, repoB := &repoLoader{name: "repo-a"}, &repoLoader{name: "repo-b"}
	catA, catB := getTestCatalogWithID("cat-a"), getTestCatalogWithID("cat-b")
	o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
		{CatalogId: "cat-a", catalog: catA, source: catA, config: cfg, loader: repoA.Load,
			steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {expect("repo-a")}}},
		{CatalogId: "cat-b", catalog: catB, source: catB, config: cfg, loader: repoB.Load,
			steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {expect("repo-b")}}},
	}}
	if err := o.Mobilize(); err != nil {
		t.Fatalf("Mobilize: %v", err)
	}
	if len(o.Evaluation_Suites) != 2 {
		t.Fatalf("got %d suites, want 2", len(o.Evaluation_Suites))
	}
	for _, suite := range o.Evaluation_Suites {
		if suite.Result != gemara.Passed {
			msg := suite.EvaluationLog.Evaluations[0].AssessmentLogs[0].Message
			t.Errorf("%s: %v: %s", suite.CatalogId, suite.Result, msg)
		}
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
		err := orchestrator.loadPayload(orchestrator.possibleSuites)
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
		err := orchestrator.loadPayload(orchestrator.possibleSuites)
		if !errors.Is(err, expectedErr) {
			t.Errorf("expected error %v, got %v", expectedErr, err)
		}
	})
}

func TestBenchmark_APICallReporter_EachLoaderRunIsCounted(t *testing.T) {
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

	if err := orchestrator.loadPayload(orchestrator.possibleSuites); err != nil {
		t.Fatalf("loadPayload failed: %v", err)
	}

	if callCount != 3 {
		t.Fatalf("expected countingLoader to be called 3 times, got %d", callCount)
	}

	calls, ok := orchestrator.apiCallsReported()
	if !ok {
		t.Fatal("expected apiCallsReported to return true")
	}
	if calls != 21 {
		t.Errorf("expected total api calls to be 21, 7 for each of 3 loads, got %d", calls)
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

// TestMobilize_LoadsOnlyRequestedSuites registers cat-a and cat-b, each with
// its own loader, and requests a subset. Each loader is its own function
// literal: closures from one literal share a cache key until #398 lands.
func TestMobilize_LoadsOnlyRequestedSuites(t *testing.T) {
	run := func(t *testing.T, requested []string, loaderA, loaderB DataLoader) (*EvaluationOrchestrator, error) {
		t.Helper()
		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Policy.ControlCatalogs = requested
		catA, catB := getTestCatalogWithID("cat-a"), getTestCatalogWithID("cat-b")
		steps := map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step_Pass}}
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
			{CatalogId: "cat-a", catalog: catA, source: catA, config: cfg, steps: steps, loader: loaderA},
			{CatalogId: "cat-b", catalog: catB, source: catB, config: cfg, steps: steps, loader: loaderB},
		}}
		return o, o.Mobilize()
	}

	t.Run("unrequested suite's loader does not run", func(t *testing.T) {
		var a, b int
		o, err := run(t, []string{"cat-a"},
			func(_ *config.Config) (any, error) { a++; return "payload-a", nil },
			func(_ *config.Config) (any, error) { b++; return "payload-b", nil })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if a != 1 || b != 0 {
			t.Errorf("loader calls: cat-a=%d cat-b=%d, want 1 and 0", a, b)
		}
		if o.possibleSuites[1].payload != nil {
			t.Errorf("unrequested suite got payload %v", o.possibleSuites[1].payload)
		}
	})

	t.Run("unrequested suite's failing loader does not fail the run", func(t *testing.T) {
		o, err := run(t, []string{"cat-a"},
			func(_ *config.Config) (any, error) { return "payload-a", nil },
			func(_ *config.Config) (any, error) {
				return nil, errors.New("cat-b needs a var this target does not set")
			})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(o.Evaluation_Suites) != 1 || o.Evaluation_Suites[0].CatalogId != "cat-a" {
			t.Fatalf("evaluated %d suites, want cat-a only", len(o.Evaluation_Suites))
		}
		if code := ExitCodeFor(o, err); code != shared.TestPass {
			t.Errorf("exit code = %d, want TestPass (%d)", code, shared.TestPass)
		}
	})

	t.Run("requested suite's failing loader still fails the run", func(t *testing.T) {
		var a int
		o, err := run(t, []string{"cat-b"},
			func(_ *config.Config) (any, error) { a++; return "payload-a", nil },
			func(_ *config.Config) (any, error) { return nil, errors.New("boom") })
		if err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("want the cat-b loader error, got %v", err)
		}
		if code := ExitCodeFor(o, err); code != shared.InternalError {
			t.Errorf("exit code = %d, want InternalError (%d)", code, shared.InternalError)
		}
		if a != 0 {
			t.Errorf("unrequested cat-a loader ran %d times", a)
		}
	})

	t.Run("loader shared by requested suites runs once per suite", func(t *testing.T) {
		var calls int
		loader := DataLoader(func(_ *config.Config) (any, error) { calls++; return "payload", nil })
		o, err := run(t, []string{"cat-a", "cat-b"}, loader, loader)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if calls != 2 {
			t.Errorf("shared loader ran %d times, want 2", calls)
		}
		if len(o.Evaluation_Suites) != 2 {
			t.Errorf("evaluated %d suites, want 2", len(o.Evaluation_Suites))
		}
	})

	t.Run("no requested suite matches: no suite loader runs", func(t *testing.T) {
		var a, b int
		o, err := run(t, []string{"cat-z"},
			func(_ *config.Config) (any, error) { a++; return "payload-a", nil },
			func(_ *config.Config) (any, error) { b++; return "payload-b", nil })
		if err == nil || !strings.Contains(err.Error(), "no requested catalogs matched") {
			t.Fatalf("want the no-match error, got %v", err)
		}
		if a != 0 || b != 0 {
			t.Errorf("loader calls: cat-a=%d cat-b=%d, want 0 and 0", a, b)
		}
		if code := ExitCodeFor(o, err); code != shared.BadUsage {
			t.Errorf("exit code = %d, want BadUsage (%d)", code, shared.BadUsage)
		}
	})
}

// TestMobilize_NothingToRunBeforeLoading checks that a run with nothing to
// evaluate reports that, even when the orchestrator loader would fail.
func TestMobilize_NothingToRunBeforeLoading(t *testing.T) {
	failing := func(calls *int) DataLoader {
		return func(*config.Config) (any, error) { *calls++; return nil, errors.New("token missing") }
	}
	cat := getTestCatalogWithID("cat-a")

	t.Run("no requested catalog matches", func(t *testing.T) {
		var calls int
		cfg := setBasicConfig()
		cfg.Policy.ControlCatalogs = []string{"cat-z"}
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
			{CatalogId: "cat-a", catalog: cat, source: cat, config: cfg},
		}}
		o.AddLoader(failing(&calls))
		err := o.Mobilize()
		if err == nil || !strings.Contains(err.Error(), "no requested catalogs matched") {
			t.Fatalf("want the no-match error, got %v", err)
		}
		if code := ExitCodeFor(o, err); code != shared.BadUsage {
			t.Errorf("exit code = %d, want BadUsage (%d)", code, shared.BadUsage)
		}
		if calls != 0 {
			t.Errorf("orchestrator loader ran %d times", calls)
		}
	})

	t.Run("no suites registered", func(t *testing.T) {
		var calls int
		cfg := setBasicConfig()
		cfg.Policy.ControlCatalogs = []string{"cat-a"}
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg}
		o.AddLoader(failing(&calls))
		err := o.Mobilize()
		if !errors.Is(err, ErrDevBug) || !strings.Contains(err.Error(), "mob50") {
			t.Fatalf("want the no-suites error, got %v", err)
		}
		if calls != 0 {
			t.Errorf("orchestrator loader ran %d times", calls)
		}
	})
}

// TestLoadPayload_ClearsSuitesOutsideTheRun checks that a suite left out of a
// later load drops the payload an earlier load gave it, so apiCallsReported
// counts only this run's payloads.
func TestLoadPayload_ClearsSuitesOutsideTheRun(t *testing.T) {
	o := &EvaluationOrchestrator{possibleSuites: []*EvaluationSuite{
		{CatalogId: "cat-a", loader: func(*config.Config) (any, error) { return &countingPayload{calls: 3}, nil }},
		{CatalogId: "cat-b", loader: func(*config.Config) (any, error) { return &countingPayload{calls: 5}, nil }},
	}}
	if err := o.loadPayload(o.possibleSuites); err != nil {
		t.Fatalf("first loadPayload failed: %v", err)
	}
	if calls, _ := o.apiCallsReported(); calls != 8 {
		t.Fatalf("first run reported %d calls, want 8", calls)
	}
	if err := o.loadPayload(o.possibleSuites[:1]); err != nil {
		t.Fatalf("second loadPayload failed: %v", err)
	}
	if o.possibleSuites[1].payload != nil {
		t.Errorf("cat-b kept payload %v from the earlier load", o.possibleSuites[1].payload)
	}
	if calls, _ := o.apiCallsReported(); calls != 3 {
		t.Errorf("second run reported %d calls, want 3 from cat-a only", calls)
	}
}

// TestLoadPayload_OnlyGivenSuites checks that a suite not passed in keeps no
// payload and its loader does not run, while the orchestrator loader still runs.
func TestLoadPayload_OnlyGivenSuites(t *testing.T) {
	// Separate function literals: closures from one literal share a cache key
	// until #398 lands.
	var orch, a, b int
	o := &EvaluationOrchestrator{possibleSuites: []*EvaluationSuite{
		{CatalogId: "cat-a", loader: func(_ *config.Config) (any, error) { a++; return "payload-a", nil }},
		{CatalogId: "cat-b", loader: func(_ *config.Config) (any, error) { b++; return "payload-b", nil }},
		{CatalogId: "cat-c"},
	}}
	o.AddLoader(func(_ *config.Config) (any, error) { orch++; return "shared", nil })

	if err := o.loadPayload([]*EvaluationSuite{o.possibleSuites[0], o.possibleSuites[2]}); err != nil {
		t.Fatalf("loadPayload failed: %v", err)
	}
	if orch != 1 || a != 1 || b != 0 {
		t.Errorf("loader calls: orchestrator=%d cat-a=%d cat-b=%d, want 1, 1, 0", orch, a, b)
	}
	if got := o.possibleSuites[0].payload; got != "payload-a" {
		t.Errorf("cat-a payload = %v, want payload-a", got)
	}
	if got := o.possibleSuites[1].payload; got != nil {
		t.Errorf("cat-b payload = %v, want nil", got)
	}
	if got := o.possibleSuites[2].payload; got != "shared" {
		t.Errorf("cat-c payload = %v, want the orchestrator payload", got)
	}
}

// TestMobilize_ChangeManager runs a step that applies a change through the
// change manager the plugin registered with AddChangeManager.
func TestMobilize_ChangeManager(t *testing.T) {
	type counts struct{ applied, reverted int }
	type result struct {
		o   *EvaluationOrchestrator
		cm  *ChangeManager
		c   counts
		err error
		log string
	}
	// runWith runs one or more catalogs whose step applies the "push" change
	// through cm, which the plugin registered with AddChangeManager.
	runWith := func(t *testing.T, cm *ChangeManager, invasive bool, revertErr error, catalogs ...string) result {
		t.Helper()
		var c counts
		change := Change{Description: "push a test commit"}
		change.AddFunctions(
			func(any) (any, error) { c.applied++; return "commit", nil },
			func(any) error { c.reverted++; return revertErr },
		)
		cm.AddChange("push", change)

		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Invasive = invasive
		cfg.Policy.ControlCatalogs = catalogs
		// The default level: change manager warnings must still reach the run log.
		var runLog strings.Builder
		cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: &runLog, Level: hclog.Error})
		step := func(_ interface{}) (gemara.Result, string, gemara.ConfidenceLevel) {
			if ok, _ := cm.Apply("push", "repo", nil); !ok {
				return gemara.Failed, "change not applied", gemara.High
			}
			return gemara.Passed, "change applied", gemara.High
		}
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg}
		for _, id := range []string{"cat-a", "cat-b"} {
			cat := getTestCatalogWithID(id)
			o.possibleSuites = append(o.possibleSuites, &EvaluationSuite{CatalogId: id, catalog: cat, source: cat, config: cfg, steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step}}})
		}
		o.AddChangeManager(cm)
		var err error
		if stderr := captureStderr(t, func() { err = o.Mobilize() }); stderr != "" {
			t.Errorf("a registered manager wrote to stderr:\n%s", stderr)
		}
		return result{o, cm, c, err, runLog.String()}
	}
	run := func(t *testing.T, invasive bool, revertErr error, catalogs ...string) result {
		t.Helper()
		return runWith(t, &ChangeManager{}, invasive, revertErr, catalogs...)
	}

	t.Run("invasive off refuses the change", func(t *testing.T) {
		r := run(t, false, nil, "cat-a")
		if r.err != nil {
			t.Fatalf("unexpected error: %v", r.err)
		}
		if r.c.applied != 0 || r.c.reverted != 0 {
			t.Errorf("applied=%d reverted=%d, want 0 and 0", r.c.applied, r.c.reverted)
		}
		if got := r.o.Evaluation_Suites[0].Result; got != gemara.Failed {
			t.Errorf("suite result = %v, want Failed from the refused change", got)
		}
		if !strings.Contains(r.log, "invasive is off") {
			t.Errorf("no warning for the refused change; log:\n%s", r.log)
		}
	})

	t.Run("invasive on applies and reverts once", func(t *testing.T) {
		r := run(t, true, nil, "cat-a")
		if r.err != nil {
			t.Fatalf("unexpected error: %v", r.err)
		}
		if r.c.applied != 1 || r.c.reverted != 1 {
			t.Errorf("applied=%d reverted=%d, want 1 and 1", r.c.applied, r.c.reverted)
		}
		if !r.cm.Changes["push"].Reverted || r.cm.Changes["push"].TargetName != "repo" {
			t.Errorf("change after run: %+v", r.cm.Changes["push"])
		}
		if code := ExitCodeFor(r.o, r.err); code != shared.TestPass {
			t.Errorf("exit code = %d, want TestPass (%d)", code, shared.TestPass)
		}
	})

	t.Run("failed revert halts the run and exits InternalError", func(t *testing.T) {
		r := run(t, true, errors.New("revert failed"), "cat-a", "cat-b")
		if !errors.Is(r.err, ErrRuntime) {
			t.Fatalf("err = %v, want CORRUPTION_FOUND", r.err)
		}
		if code := ExitCodeFor(r.o, r.err); code != shared.InternalError {
			t.Errorf("exit code = %d, want InternalError (%d)", code, shared.InternalError)
		}
		if r.c.applied != 1 || r.c.reverted != 1 {
			t.Errorf("applied=%d reverted=%d, want 1 and 1: cat-b must not run", r.c.applied, r.c.reverted)
		}
		if len(r.o.Evaluation_Suites) != 1 || !r.o.Evaluation_Suites[0].CorruptedState {
			t.Errorf("want only cat-a, marked corrupted; got %d suites", len(r.o.Evaluation_Suites))
		}
	})

	t.Run("a registered manager that called Allow is refused with invasive off", func(t *testing.T) {
		cm := &ChangeManager{}
		captureStderr(t, cm.Allow)
		r := runWith(t, cm, false, nil, "cat-a")
		if r.err != nil {
			t.Fatalf("unexpected error: %v", r.err)
		}
		// A change applied here would never be reverted, since the SDK does
		// not attach the manager to a run with invasive off.
		if r.c.applied != 0 || r.c.reverted != 0 {
			t.Errorf("applied=%d reverted=%d, want 0 and 0", r.c.applied, r.c.reverted)
		}
		if got := r.o.Evaluation_Suites[0].Result; got != gemara.Failed {
			t.Errorf("suite result = %v, want Failed from the refused change", got)
		}
		if strings.Count(r.log, "ChangeManager.Allow or Allowed has no effect on a change manager registered with AddChangeManager") != 1 || !strings.Contains(r.log, "drop the Allow call") {
			t.Errorf("want one line telling the plugin to drop Allow:\n%s", r.log)
		}
		if strings.Contains(r.log, "change applied only because") {
			t.Errorf("the run log says Allow applied a change:\n%s", r.log)
		}
	})

	t.Run("a registered manager that called Allow applies and reverts with invasive on", func(t *testing.T) {
		cm := &ChangeManager{}
		captureStderr(t, cm.Allow)
		r := runWith(t, cm, true, nil, "cat-a")
		if r.err != nil {
			t.Fatalf("unexpected error: %v", r.err)
		}
		if r.c.applied != 1 || r.c.reverted != 1 {
			t.Errorf("applied=%d reverted=%d, want 1 and 1", r.c.applied, r.c.reverted)
		}
		if strings.Contains(r.log, "has no effect") || strings.Contains(r.log, "change applied only because") {
			t.Errorf("an invasive run warned about Allow:\n%s", r.log)
		}
	})

	t.Run("a registered manager that called Allow warns when invasive is off", func(t *testing.T) {
		cm := &ChangeManager{}
		captureStderr(t, cm.Allow)
		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Policy.ControlCatalogs = []string{"cat-a"}
		var runLog strings.Builder
		cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: &runLog, Level: hclog.Error})
		cat := getTestCatalogWithID("cat-a")
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
			{CatalogId: "cat-a", catalog: cat, source: cat, config: cfg, steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step_Pass}}},
		}}
		o.AddChangeManager(cm)
		var err error
		out := captureStderr(t, func() { err = o.Mobilize() })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(out, "ChangeManager.Allow or Allowed has no effect on a change manager registered with AddChangeManager") {
			t.Errorf("warning went to stderr, want the run logger:\n%s", out)
		}
		if !strings.Contains(runLog.String(), "[ERROR]") || !strings.Contains(runLog.String(), "ChangeManager.Allow or Allowed has no effect on a change manager registered with AddChangeManager") {
			t.Errorf("no warning for Allow in the run log at the default level:\n%s", runLog.String())
		}
	})
	t.Run("Mobilize gives the manager the run logger when it logs warnings", func(t *testing.T) {
		cm := &ChangeManager{}
		captureStderr(t, cm.Allow)
		cfg := setBasicConfig()
		cfg.Write = false
		cfg.Policy.ControlCatalogs = []string{"cat-a"}
		var runLog strings.Builder
		cfg.Logger = hclog.New(&hclog.LoggerOptions{Output: &runLog, Level: hclog.Warn})
		cat := getTestCatalogWithID("cat-a")
		o := &EvaluationOrchestrator{ServiceName: "test-service", PluginName: "test-plugin", config: cfg, possibleSuites: []*EvaluationSuite{
			{CatalogId: "cat-a", catalog: cat, source: cat, config: cfg, steps: map[string][]gemara.AssessmentStep{"CCC.Core.C01.TR01": {step_Pass}}},
		}}
		o.AddChangeManager(cm)
		var err error
		out := captureStderr(t, func() { err = o.Mobilize() })
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(out, "ChangeManager.Allow or Allowed has no effect on a change manager registered with AddChangeManager") {
			t.Errorf("warning went to stderr, want the run logger:\n%s", out)
		}
		if !strings.Contains(runLog.String(), "ChangeManager.Allow or Allowed has no effect on a change manager registered with AddChangeManager") {
			t.Errorf("no warning for Allow in the run log:\n%s", runLog.String())
		}
	})
}
