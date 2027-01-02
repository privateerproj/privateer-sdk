package pluginkit_test

import (
	"fmt"
	"testing/fstest"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

const changeCatalog = `metadata:
  id: change-catalog
  author: {id: example, name: example, type: Software}
title: Example
controls:
  - id: C1
    title: Versioning is enabled on the bucket
    objective: o
    assessment-requirements:
      - {id: C1.1, text: t, applicability: [all]}
`

// runWithChange evaluates one requirement whose step makes a change to the
// target to test it, with invasive set as given, and returns what happened to
// the target. The change manager is registered with the orchestrator, which is
// what makes a run's invasive setting decide whether changes are allowed and
// reverts every change when the suite ends.
func runWithChange(invasive bool) []string {
	viper.Reset()
	defer viper.Reset()
	viper.Set("service", "bucket-a")
	viper.Set("write", false)
	viper.Set("loglevel", "off")
	viper.Set("invasive", invasive)
	viper.Set("targets.bucket-a.policy.catalogs", []string{"change-catalog"})
	viper.Set("targets.bucket-a.policy.applicability", []string{"all"})

	var events []string
	change := pluginkit.Change{TargetName: "bucket versioning", Description: "turn versioning on to see whether it can be disabled"}
	change.AddFunctions(
		func(any) (any, error) {
			events = append(events, "applied: versioning on")
			return "was off", nil
		},
		func(previous any) error {
			events = append(events, fmt.Sprintf("reverted: versioning %v", previous))
			return nil
		},
	)
	changes := &pluginkit.ChangeManager{}
	changes.AddChange("versioning", change)

	step := func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		applied, _ := changes.Apply("versioning", "bucket-a", nil)
		if !applied {
			events = append(events, "refused: the run is not invasive")
			return gemara.NeedsReview, "a change is needed to test this and the run is not invasive", gemara.High
		}
		return gemara.Passed, "versioning can be disabled", gemara.High
	}

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "scanner", PluginVersion: "1.0.0"}
	orchestrator.AddLoader(func(*config.Config) (any, error) { return "payload", nil })
	orchestrator.AddChangeManager(changes)
	if err := orchestrator.AddReferenceCatalogs("data", fstest.MapFS{"data/c.yaml": {Data: []byte(changeCatalog)}}); err != nil {
		panic(err)
	}
	if err := orchestrator.AddEvaluationSuite("change-catalog", nil, map[string][]gemara.AssessmentStep{"C1.1": {step}}); err != nil {
		panic(err)
	}
	if err := orchestrator.Mobilize(); err != nil {
		panic(err)
	}
	return events
}

// A change a step makes to the target is applied only when the run is
// invasive, and the orchestrator reverts it when the suite ends, so the target
// is left as the step found it.
func ExampleChangeManager() {
	for _, event := range runWithChange(true) {
		fmt.Println(event)
	}
	// Output:
	// applied: versioning on
	// reverted: versioning was off
}

// When the run is not invasive, Apply refuses, nothing is changed and so
// nothing needs reverting, and the step can say that it needs a person.
func ExampleChangeManager_notInvasive() {
	for _, event := range runWithChange(false) {
		fmt.Println(event)
	}
	// Output:
	// refused: the run is not invasive
}
