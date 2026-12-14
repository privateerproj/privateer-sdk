package waiver_test

import (
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/results"
	"github.com/privateerproj/privateer-sdk/waiver"
)

const runCatalog = `metadata:
  id: test-catalog
  author: {id: test, name: test, type: Software}
title: Test
controls:
  - id: C1
    title: Passes
    objective: o
    assessment-requirements:
      - {id: C1.1, text: t, applicability: [all]}
  - id: C2
    title: Fails
    objective: o
    assessment-requirements:
      - {id: C2.1, text: t, applicability: [all]}
      - {id: C2.2, text: t, applicability: [all]}
`

func outcomeOf(result gemara.Result) gemara.AssessmentStep {
	return func(any) (gemara.Result, string, gemara.ConfidenceLevel) { return result, "message", gemara.High }
}

// evaluate writes the results of a run the way a plugin does, so these tests
// fail if what is written stops matching what waivers read.
func evaluate(t *testing.T, output string, second gemara.Result) results.Report {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir := t.TempDir()
	viper.Set("service", "repo")
	viper.Set("write", true)
	viper.Set("write-directory", dir)
	viper.Set("output", output)
	viper.Set("loglevel", "off")
	viper.Set("targets.repo.policy.catalogs", []string{"test-catalog"})
	viper.Set("targets.repo.policy.applicability", []string{"all"})

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "scanner"}
	orchestrator.AddLoader(func(*config.Config) (any, error) { return "payload", nil })
	if err := orchestrator.AddReferenceCatalogs("data", fstest.MapFS{"data/c.yaml": {Data: []byte(runCatalog)}}); err != nil {
		t.Fatalf("catalog: %v", err)
	}
	steps := map[string][]gemara.AssessmentStep{
		"C1.1": {outcomeOf(gemara.Passed)},
		"C2.1": {outcomeOf(gemara.Failed)},
		"C2.2": {outcomeOf(second)},
	}
	if err := orchestrator.AddEvaluationSuite("test-catalog", nil, steps); err != nil {
		t.Fatalf("suite: %v", err)
	}
	if err := orchestrator.Mobilize(); err != nil {
		t.Fatalf("Mobilize: %v", err)
	}
	report, err := results.Summarize(dir, "")
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	return report
}

var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func applyTo(t *testing.T, report results.Report, file waiver.File) waiver.Outcome {
	t.Helper()
	outcome, err := waiver.Apply(report, file, waiver.Options{Now: now})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return outcome
}

// A baseline of a real run must make that run pass, in every output format,
// and the next new failure must fail it again.
func TestBaselineOfARealRun(t *testing.T) {
	for _, output := range []string{"yaml", "json", "gemara"} {
		t.Run(output, func(t *testing.T) {
			report := evaluate(t, output, gemara.Passed)
			before := applyTo(t, report, waiver.New())
			if before.Unwaived != 1 || before.Findings[0].Control != "C2" || before.Findings[0].Catalog != "test-catalog" {
				t.Fatalf("findings = %+v", before.Findings)
			}
			if !slices.Equal(before.Findings[0].Uncovered, []string{"C2.1"}) {
				t.Errorf("uncovered = %v, want C2.1", before.Findings[0].Uncovered)
			}

			file := waiver.New()
			options := waiver.BaselineOptions{Reason: "existing", Expires: "2027-03-01", PerRequirement: true}
			if _, err := waiver.Baseline(before, &file, options, now); err != nil {
				t.Fatalf("Baseline: %v", err)
			}
			if after := applyTo(t, report, file); !after.Passed() {
				t.Errorf("the run still fails: %+v", after.Findings)
			}

			worse := applyTo(t, evaluate(t, output, gemara.Failed), file)
			if worse.Passed() || !slices.Equal(worse.Findings[0].Uncovered, []string{"C2.2"}) {
				t.Errorf("a new failure was accepted: %+v", worse.Findings)
			}
		})
	}
}
