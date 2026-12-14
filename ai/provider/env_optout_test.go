package provider

import (
	"strings"
	"testing"

	sdkconfig "github.com/privateerproj/privateer-sdk/config"
	"github.com/spf13/viper"
)

// Pins what docs/ai-assist.md tells operators about turning AI off from the
// environment, over a config file that turns it on.
func TestConfigFromSDKConfig_EnvironmentOptOut(t *testing.T) {
	for name, tc := range map[string]struct {
		env string
		on  bool
	}{
		"none turns AI off":     {env: "none"},
		"empty counts as unset": {env: "", on: true},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			// The environment setup the pvtr command applies.
			viper.SetEnvPrefix("PVTR")
			viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
			viper.AutomaticEnv()
			viper.SetConfigType("yaml")
			if err := viper.ReadConfig(strings.NewReader("ai_provider: openai")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PVTR_AI_PROVIDER", tc.env)

			// Through NewConfig, which copies the inherited settings into Vars.
			_, on, err := ConfigFromSDKConfig(sdkconfig.NewConfig(nil))

			if err != nil || on != tc.on {
				t.Errorf("PVTR_AI_PROVIDER=%q: got on=%t, err=%v, want on=%t", tc.env, on, err, tc.on)
			}
		})
	}
}
