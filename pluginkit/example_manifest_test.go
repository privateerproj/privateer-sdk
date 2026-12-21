package pluginkit_test

import (
	"fmt"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// PublishManifest is what `pvtr publish` asks a plugin for. It is read from the
// plugin itself, so nothing in it is a publish-time flag that someone who does
// not own the plugin could forge. A plugin that declares no catalogs evaluates
// nothing, so it is refused, with the call that fixes it.
func ExampleEvaluationOrchestrator_PublishManifest() {
	orchestrator := &pluginkit.EvaluationOrchestrator{
		PluginName: "pvtr-github-repo-scanner",
		Publisher:  "ossf",
		License:    "Apache-2.0",
	}

	_, err := orchestrator.PublishManifest()
	fmt.Println(err)
	// Output: plugin has no catalogs, so it evaluates nothing and cannot be published; declare them with AddCatalogs first
}

// A plugin that declares catalogs but registers no suite to evaluate them is
// not publishable, and says so, instead of publishing a plugin that claims a
// catalog it never checks.
func ExampleEvaluationOrchestrator_PublishManifest_noSuite() {
	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "pvtr-github-repo-scanner", Publisher: "ossf", License: "Apache-2.0"}
	if err := orchestrator.AddCatalogs("ossf/osps-baseline@v2025.02"); err != nil {
		panic(err)
	}

	_, err := orchestrator.PublishManifest()
	fmt.Println(err)
	// Output: plugin declares catalogs but registers no evaluation steps; add a suite with AddEvaluationSuite first
}

// AddCatalogs refuses a coordinate that is not <namespace>/<id>@<version>, when
// the plugin is built and not when a user first runs it.
func ExampleEvaluationOrchestrator_AddCatalogs_invalid() {
	orchestrator := &pluginkit.EvaluationOrchestrator{}
	fmt.Println(orchestrator.AddCatalogs("osps-baseline") != nil)
	fmt.Println(orchestrator.AddCatalogs("ossf/osps-baseline@v2025.02") == nil)
	// Output:
	// true
	// true
}
