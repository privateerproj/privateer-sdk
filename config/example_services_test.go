package config_test

import (
	"fmt"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
)

// GetServicePlugin returns the grc.store coordinate a target runs, and
// GetServiceVersion the version it pins. A leading "v" before a digit is
// stripped from the version, so "v1.4.0" and "1.4.0" mean the same release.
func ExampleGetServicePlugin() {
	viper.Reset()
	defer viper.Reset()
	viper.Set("targets", map[string]interface{}{
		"my-repo": map[string]interface{}{"plugin": "ossf/pvtr-github-repo-scanner", "version": "v1.4.0"},
		"my-org":  map[string]interface{}{"plugin": "ossf/pvtr-github-org-scanner"},
	})

	fmt.Println(config.GetServicePlugin("my-repo"), config.GetServiceVersion("my-repo"))
	fmt.Println(config.GetServicePlugin("my-org"), config.GetServiceVersion("my-org") == "")
	fmt.Println(config.GetServicePlugin("unknown") == "")
	// Output:
	// ossf/pvtr-github-repo-scanner 1.4.0
	// ossf/pvtr-github-org-scanner true
	// true
}

// require-signed-plugins is off unless a flag, an environment variable or the
// config file turns it on.
func ExampleRequireSignedPlugins() {
	viper.Reset()
	defer viper.Reset()
	fmt.Println(config.RequireSignedPlugins())

	viper.Set("require-signed-plugins", true)
	fmt.Println(config.RequireSignedPlugins())
	// Output:
	// false
	// true
}
