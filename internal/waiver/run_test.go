package waiver_test

import (
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/waiver"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/results"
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

func waived(control, requirement, expires string) waiver.File {
	file := waiver.New()
	file.Waivers = []waiver.Waiver{{
		ID: "W-1", Target: "repo", Control: control, Requirement: requirement,
		Reason: "tracked in issue 12", Expires: expires,
	}}
	return file
}

// A failing run needs a waiver, and what a plugin writes in every output format
// is what waivers read.
func TestApplyToARealRun(t *testing.T) {
	for _, output := range []string{"yaml", "json", "gemara"} {
		t.Run(output, func(t *testing.T) {
			report := evaluate(t, output, gemara.Passed)

			before := applyTo(t, report, waiver.New())
			if before.Passed() || before.Unwaived != 1 {
				t.Fatalf("a failing run with no waivers passed: %+v", before)
			}
			f := before.Findings[0]
			if f.Target != "repo" || f.Control != "C2" || f.Catalog != "test-catalog" || f.State != waiver.Unwaived {
				t.Fatalf("finding = %+v", f)
			}
			if !slices.Equal(f.Uncovered, []string{"C2.1"}) {
				t.Errorf("uncovered = %v, want C2.1", f.Uncovered)
			}

			if after := applyTo(t, report, waived("C2", "", "2027-03-01")); !after.Passed() || after.Waived != 1 {
				t.Errorf("a waiver for the control did not accept it: %+v", after)
			}
		})
	}
}

// A waiver for one requirement accepts a control only while it covers every
// failing requirement in it: a second failure in the control is a new finding.
func TestApplyToARealRun_RequirementWaiverDoesNotCoverANewFailure(t *testing.T) {
	file := waived("C2", "C2.1", "2027-03-01")

	if got := applyTo(t, evaluate(t, "yaml", gemara.Passed), file); !got.Passed() {
		t.Fatalf("the one failing requirement was waived and the run still fails: %+v", got.Findings)
	}
	worse := applyTo(t, evaluate(t, "yaml", gemara.Failed), file)
	if worse.Passed() || !slices.Equal(worse.Findings[0].Uncovered, []string{"C2.2"}) {
		t.Errorf("a new failure was accepted: %+v", worse.Findings)
	}
}

// A waiver stops applying the day after its last day, and the finding is
// reported as expired, not as if it had never been waived.
func TestApplyToARealRun_ExpiredWaiver(t *testing.T) {
	report := evaluate(t, "yaml", gemara.Passed)

	onTheLastDay := applyTo(t, report, waived("C2", "", "2026-12-15"))
	if !onTheLastDay.Passed() {
		t.Errorf("a waiver on its last day did not apply: %+v", onTheLastDay.Findings)
	}
	afterIt := applyTo(t, report, waived("C2", "", "2026-12-14"))
	if afterIt.Passed() || afterIt.Expired != 1 || afterIt.Findings[0].State != waiver.Expired {
		t.Errorf("an expired waiver was not reported as expired: %+v", afterIt)
	}
}
