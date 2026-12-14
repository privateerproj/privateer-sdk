package install

import (
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// ensureConfigLoaded refuses to install when ReadConfig logged a config-load
// error and carried on. Because viper state stays empty on failure,
// require-signed-plugins and other settings would silently fall back to zero
// values. A missing default config (where ReadConfig records nil) is allowed.
func ensureConfigLoaded() error {
	if err := configload.Err(); err != nil {
		return &configUnreadableError{path: viper.ConfigFileUsed(), err: err}
	}
	return nil
}
