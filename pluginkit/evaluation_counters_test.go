package pluginkit

import (
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"
)

func TestMobilizeRepeatedSummaryCounters(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second gemara.Result
		benchmark     bool
	}{
		{"passed", gemara.Passed, gemara.Passed, false},
		{"failed", gemara.Failed, gemara.Failed, false},
		{"needs review", gemara.NeedsReview, gemara.NeedsReview, false},
		{"failed to passed", gemara.Failed, gemara.Passed, false},
		{"needs review to passed", gemara.NeedsReview, gemara.Passed, false},
		{"benchmark", gemara.Passed, gemara.Passed, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)

			cfg := setBasicConfig()
			cfg.Policy.ControlCatalogs = []string{"CCC.ObjStor"}
			cfg.Write = false
			cfg.Benchmark = tc.benchmark
			cfg.WriteDirectory = t.TempDir()

			decision := tc.first

			step := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
				return decision, "synthetic assessment", gemara.High
			}

			suite := &EvaluationSuite{
				CatalogId: "CCC.ObjStor",
				catalog:   getTestCatalogWithRequirements(),
				steps: map[string][]gemara.AssessmentStep{
					"CCC.Core.C01.TR01": {step},
				},
				config: cfg,
			}

			orchestrator := &EvaluationOrchestrator{
				ServiceName: "test-service",
				PluginName:  "test-plugin",
				config:      cfg,
				possibleSuites: []*EvaluationSuite{
					suite,
				},
			}

			for i, result := range []gemara.Result{tc.first, tc.second} {
				run := i + 1
				decision = result
				if err := orchestrator.Mobilize(); err != nil {
					t.Fatalf("run %d: %v", run, err)
				}

				got := [4]int{
					suite.evalSuccesses,
					suite.evalFailures,
					suite.evalWarnings,
					suite.evalNotApplicable,
				}

				want := [4]int{}
				switch result {
				case gemara.Passed:
					want[0] = 1
				case gemara.Failed:
					want[1] = 1
				case gemara.NeedsReview:
					want[2] = 1
				}

				if suite.Result != result || suite.EvaluationLog.Result != result {
					t.Errorf("run %d: suite/log = %v/%v, want %v",
						run, suite.Result, suite.EvaluationLog.Result, result)
				}

				if tc.benchmark && len(suite.stepTimings) != 1 {
					t.Errorf("run %d: got %d step timings, want 1",
						run, len(suite.stepTimings))
				}

				if got != want {
					t.Errorf("run %d: counters = %v, want %v",
						run, got, want)
				}
			}
		})
	}
}
