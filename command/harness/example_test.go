package harness_test

import (
	"fmt"
	"os"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command/harness"
)

// ValidateCoordinate is the check `pvtr install` and the autoinstall preflight
// run before they contact grc.store, so a tool that inspects a config can tell
// which plugins would be refused. It makes no network call.
func ExampleValidateCoordinate() {
	for _, arg := range []string{
		"ossf/pvtr-github-repo-scanner",
		"ossf/pvtr-github-repo-scanner@1.4.0",
		"pvtr-github-repo-scanner",
		"local/my-plugin",
		"ossf/bad name",
	} {
		if err := harness.ValidateCoordinate(arg); err != nil {
			fmt.Printf("%-37s refused: %v\n", arg, err)
			continue
		}
		fmt.Printf("%-37s ok\n", arg)
	}
	// Output:
	// ossf/pvtr-github-repo-scanner         ok
	// ossf/pvtr-github-repo-scanner@1.4.0   ok
	// pvtr-github-repo-scanner              refused: "pvtr-github-repo-scanner" is not a grc.store coordinate — use <namespace>/<plugin_id> (e.g. ossf/pvtr-github-repo)
	// local/my-plugin                       refused: namespace "local" is reserved
	// ossf/bad name                         refused: invalid plugin id "bad name"
}

// HubURL resolves the hub the SDK talks to the way install, search and outdated
// do: the hub-url setting, then PVTR_HUB_URL, then the default, with no
// trailing slash.
func ExampleHubURL() {
	viper.Reset()
	defer viper.Reset()

	// viper.Reset does not touch the process environment, and HubURL reads
	// PVTR_HUB_URL, so clear it here and put it back afterwards. Otherwise the
	// first line below would print false on a machine that sets it.
	if old, ok := os.LookupEnv("PVTR_HUB_URL"); ok {
		_ = os.Unsetenv("PVTR_HUB_URL")
		defer func() { _ = os.Setenv("PVTR_HUB_URL", old) }()
	}
	fmt.Println(harness.HubURL() == harness.DefaultHubURL)

	viper.Set("hub-url", "http://localhost:8088/")
	fmt.Println(harness.HubURL())
	// Output:
	// true
	// http://localhost:8088
}
