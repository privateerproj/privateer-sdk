package provider_test

import "github.com/privateerproj/privateer-sdk/config"

// sdkConfig is what a plugin receives: the vars of the running target.
func sdkConfig(vars map[string]interface{}) config.Config {
	return config.Config{Vars: vars}
}
