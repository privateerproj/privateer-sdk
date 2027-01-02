package pluginkit_test

import (
	"fmt"
	"os"
	"testing/fstest"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// exampleCatalog has two requirements, one for each maturity level.
const exampleCatalog = `title: Example Catalog
metadata:
  id: example
  type: ControlCatalog
  gemara-version: v1.0.0
  description: A catalog for the Plan example.
  author: {id: example, name: Example, type: Human}
controls:
  - id: EX.C01
    title: Branch protection
    objective: Protect the default branch.
    assessment-requirements:
      - id: EX.C01.TR01
        text: The default branch MUST require a review.
        applicability: [maturity-1]
      - id: EX.C01.TR02
        text: The default branch MUST require two reviews.
        applicability: [maturity-2]
`

// Plan works out what a run would do for the configured target without
// running a loader or a step: here a target at maturity-1 runs the step for
// the maturity-1 requirement, and the maturity-2 one is Not Applicable.
func ExampleEvaluationOrchestrator_Plan() {
	viper.Reset()
	defer viper.Reset()
	viper.Set("service", "my-repo")
	viper.Set("write", false)
	viper.Set("policy.catalogs", []string{"example"})
	viper.Set("policy.applicability", []string{"maturity-1"})

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "example-plugin", PluginVersion: "1.0.0"}
	catalogs := fstest.MapFS{"catalogs/example.yaml": {Data: []byte(exampleCatalog)}}
	if err := orchestrator.AddReferenceCatalogs("catalogs", catalogs); err != nil {
		fmt.Println(err)
		return
	}
	review := gemara.NamedStep("checkReviews", func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		return gemara.Passed, "reviews required", gemara.High
	})
	if err := orchestrator.AddEvaluationSuite("example", nil, map[string][]gemara.AssessmentStep{
		"EX.C01.TR01": {review},
		"EX.C01.TR02": {review},
	}); err != nil {
		fmt.Println(err)
		return
	}

	plan, err := orchestrator.Plan()
	if err != nil {
		fmt.Println(err)
		return
	}
	_ = pluginkit.WritePlanText(os.Stdout, plan)
	// Output:
	// Plan for my-repo with example-plugin 1.0.0
	// Applicability: maturity-1
	// Requested catalogs: example
	//
	// example: 1 runs, 1 not applicable, 0 no steps, 0 invalid
	//   runs            EX.C01  EX.C01.TR01  checkReviews
	//   not applicable  EX.C01  EX.C01.TR02  applies to maturity-2; the run requests maturity-1
}
