package install

import (
	"fmt"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// ensureConfigLoaded refuses to install when ReadConfig logged a config-load
// error and carried on. Because viper state stays empty on failure,
// require-signed-plugins and other settings would silently fall back to zero
// values. A missing default config (where ReadConfig records nil) is allowed.
func ensureConfigLoaded() error {
	if err := configload.Err(); err != nil {
		if path := viper.ConfigFileUsed(); path != "" {
			return fmt.Errorf("config %s could not be read: %w", path, err)
		}
		return fmt.Errorf("the active config could not be read: %w", err)
	}
	return nil
}
