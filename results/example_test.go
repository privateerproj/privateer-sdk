package results_test

import (
	"fmt"
	"os"
	"testing/fstest"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/results"
)

// exampleCatalog is a two-control catalog: C1 will pass and C2 will fail.
const exampleCatalog = `metadata:
  id: example-catalog
  author: {id: example, name: example, type: Software}
title: Example
controls:
  - id: C1
    title: Repository has a license
    objective: o
    assessment-requirements:
      - {id: C1.1, text: t, applicability: [all]}
  - id: C2
    title: Releases are signed
    objective: o
    assessment-requirements:
      - {id: C2.1, text: t, applicability: [all], recommendation: Sign each release with the project key}
`

// writeExampleRun runs a tiny evaluation the way a plugin does and leaves its
// results in dir, so the examples read what a real run writes. It panics on
// failure, which an example's output would then show.
func writeExampleRun(dir, target string) {
	viper.Reset()
	defer viper.Reset()
	viper.Set("service", target)
	viper.Set("write", true)
	viper.Set("write-directory", dir)
	viper.Set("output", "yaml")
	viper.Set("loglevel", "off")
	viper.Set("targets."+target+".policy.catalogs", []string{"example-catalog"})
	viper.Set("targets."+target+".policy.applicability", []string{"all"})

	passes := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		return gemara.Passed, "LICENSE found", gemara.High
	}
	fails := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		return gemara.Failed, "release v1.2.0 has no signature", gemara.High
	}

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "scanner", PluginVersion: "1.0.0"}
	orchestrator.AddLoader(func(*config.Config) (any, error) { return "payload", nil })
	if err := orchestrator.AddReferenceCatalogs("data", fstest.MapFS{"data/c.yaml": {Data: []byte(exampleCatalog)}}); err != nil {
		panic(err)
	}
	steps := map[string][]gemara.AssessmentStep{"C1.1": {passes}, "C2.1": {fails}}
	if err := orchestrator.AddEvaluationSuite("example-catalog", nil, steps); err != nil {
		panic(err)
	}
	if err := orchestrator.Mobilize(); err != nil {
		panic(err)
	}
}

// Summarize reads the results a run wrote. The report has one target per
// directory, the worst result of any control as the target's result, and the
// controls that did not pass with the assessments that explain why.
func ExampleSummarize() {
	dir, _ := os.MkdirTemp("", "results-example")
	defer func() { _ = os.RemoveAll(dir) }()
	writeExampleRun(dir, "my-repo")

	report, err := results.Summarize(dir, "")
	if err != nil {
		panic(err)
	}
	for _, target := range report.Targets {
		fmt.Printf("%s: %s (plugin %s %s)\n", target.Target, target.Result, target.Plugin, target.PluginVersion)
		for _, suite := range target.Suites {
			for _, control := range suite.Controls {
				fmt.Printf("  %s %s: %s\n", suite.Catalog, control.ID, control.Result)
				for _, a := range control.Assessments {
					fmt.Printf("    %s: %s (%s)\n", a.Requirement, a.Message, a.Recommendation)
				}
			}
		}
	}
	// Output:
	// my-repo: Failed (plugin scanner 1.0.0)
	//   example-catalog C1: Passed
	//   example-catalog C2: Failed
	//     C2.1: release v1.2.0 has no signature (Sign each release with the project key)
}

// A report counts findings by result, so a CI step can gate on it: Count adds
// up the results it is given.
func ExampleReport_Count() {
	dir, _ := os.MkdirTemp("", "results-example")
	defer func() { _ = os.RemoveAll(dir) }()
	writeExampleRun(dir, "my-repo")

	report, err := results.Summarize(dir, "")
	if err != nil {
		panic(err)
	}
	fmt.Println("passed:", report.Count("Passed"))
	fmt.Println("failed:", report.Count("Failed"))
	fmt.Println("needs attention:", report.Count("Failed", "Unknown", "Needs Review"))
	// Output:
	// passed: 1
	// failed: 1
	// needs attention: 1
}

// A target names one directory under the results directory, and matching it
// ignores case. Asking for a target that wrote nothing is an error, so a gate
// cannot pass without having read anything.
func ExampleSummarize_target() {
	dir, _ := os.MkdirTemp("", "results-example")
	defer func() { _ = os.RemoveAll(dir) }()
	writeExampleRun(dir, "my-repo")

	report, err := results.Summarize(dir, "MY-REPO")
	fmt.Println(len(report.Targets), err)

	_, err = results.Summarize(dir, "other-repo")
	fmt.Println(err != nil)
	// Output:
	// 1 <nil>
	// true
}

// Order lists every result value, worst first, so a caller can rank results or
// pick the worst of several without knowing the strings.
func ExampleOrder() {
	for _, result := range results.Order() {
		fmt.Println(result)
	}
	// Output:
	// Failed
	// Unknown
	// Needs Review
	// Passed
	// Not Applicable
	// Not Run
}
