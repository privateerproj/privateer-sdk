package pluginkit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/goccy/go-yaml"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/shared"
)

func TestGemaraOutput_NilSteps(t *testing.T) {
	const catalogID = "example"
	const requirementID = "C1.R1"
	const passingID = "C2.R1"
	const nilStep = "Assessment step is nil"
	passName := gemara.AssessmentStep(step_Pass).String()
	steps := map[string][]gemara.AssessmentStep{
		requirementID: {step_Pass, nil},
		passingID:     {step_Pass},
	}

	for _, tc := range []struct {
		name       string
		typed      bool
		benchmark  bool
		outOfScope bool
		wantResult gemara.Result
		wantExit   int
	}{
		{name: "plain", wantResult: gemara.Unknown, wantExit: shared.TestFail},
		{name: "benchmark", benchmark: true, wantResult: gemara.Unknown, wantExit: shared.TestFail},
		{name: "typed", typed: true, wantResult: gemara.Unknown, wantExit: shared.TestFail},
		{name: "typed benchmark", typed: true, benchmark: true, wantResult: gemara.Unknown, wantExit: shared.TestFail},
		{name: "out of scope", outOfScope: true, wantResult: gemara.NotApplicable, wantExit: shared.TestPass},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := setBasicConfig()
			cfg.Output = "gemara"
			cfg.Write = true
			cfg.WriteDirectory = t.TempDir()
			cfg.Benchmark = tc.benchmark
			cfg.Policy.ControlCatalogs = []string{catalogID}
			applicability := requestedApplicability
			if tc.outOfScope {
				applicability = []string{"tlp-red"}
			}
			catalog := &gemara.ControlCatalog{
				Metadata: gemara.Metadata{Id: catalogID},
				Controls: []gemara.Control{
					{Id: "C1", Title: "First control", Objective: "Check first control", AssessmentRequirements: []gemara.AssessmentRequirement{
						{Id: requirementID, Applicability: applicability},
					}},
					{Id: "C2", Title: "Second control", Objective: "Check second control", AssessmentRequirements: []gemara.AssessmentRequirement{
						{Id: passingID, Applicability: requestedApplicability},
					}},
				},
			}
			orch := &EvaluationOrchestrator{
				PluginName: "test-plugin", config: cfg,
				referenceCatalogs: map[string]*gemara.ControlCatalog{catalogID: catalog},
			}
			var err error
			wantSteps := []string{passName, nilStep}
			if tc.typed {
				loader := func(*config.Config) (any, error) { return testPayload{}, nil }
				typedSteps := map[string][]pluginTypedStep{
					requirementID: {typedStep_BranchProtection, nil},
					passingID:     {typedStep_BranchProtection},
				}
				err = AddEvaluationSuiteTyped(orch, catalogID, loader, typedSteps)
				wantSteps[0] = FuncName(typedStep_BranchProtection)
			} else {
				err = orch.AddEvaluationSuite(catalogID, nil, steps)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := orch.Mobilize(); err != nil {
				t.Fatalf("Mobilize: %v", err)
			}
			if got := ExitCodeFor(orch, nil); got != tc.wantExit {
				t.Errorf("exit code = %d, want %d", got, tc.wantExit)
			}
			data, err := os.ReadFile(filepath.Join(cfg.WriteDirectory, cfg.ServiceName, cfg.ServiceName+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			var logs []gemara.EvaluationLog
			if err := yaml.Unmarshal(data, &logs); err != nil {
				t.Fatalf("decode Gemara output: %v", err)
			}
			if len(logs) != 1 || len(logs[0].Evaluations) != 2 || len(logs[0].Evaluations[0].AssessmentLogs) != 1 {
				t.Fatalf("unexpected evaluation log structure:\n%s", data)
			}
			if result := logs[0].Evaluations[1].Result; result != gemara.Passed {
				t.Errorf("control without nil steps = %v, want Passed", result)
			}
			assessment := logs[0].Evaluations[0].AssessmentLogs[0]
			if assessment.Result != tc.wantResult || assessment.StepsExecuted != 0 {
				t.Errorf("assessment %q = %v with %d steps executed, want %v with 0 steps", requirementID, assessment.Result, assessment.StepsExecuted, tc.wantResult)
			}
			var names []string
			for _, step := range assessment.Steps {
				if step == nil {
					t.Fatal("expected a string in the Gemara steps list, got null")
				}
				names = append(names, step.String())
			}
			if !slices.Equal(names, wantSteps) {
				t.Errorf("steps = %q, want %q", names, wantSteps)
			}
			original := orch.Evaluation_Suites[0].EvaluationLog.Evaluations[0].AssessmentLogs[0].Steps
			if len(original) != 2 || original[0] == nil || original[1] != nil {
				t.Errorf("writing results changed the original assessment steps: %v", original)
			}
			if tc.benchmark {
				data, err := os.ReadFile(filepath.Join(cfg.WriteDirectory, cfg.ServiceName, BenchmarkFileName))
				if err != nil {
					t.Fatal(err)
				}
				var report BenchmarkReport
				if err := json.Unmarshal(data, &report); err != nil {
					t.Fatal(err)
				}
				if len(report.Suites) != 1 || len(report.Suites[0].Steps) != 1 || report.Suites[0].Steps[0].RequirementId != passingID {
					t.Errorf("expected timings for %s only, got %+v", passingID, report.Suites)
				}
			}
		})
	}
}
