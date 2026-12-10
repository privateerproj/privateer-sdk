package provider

import (
	"slices"
	"testing"

	sdkconfig "github.com/privateerproj/privateer-sdk/config"
	"github.com/spf13/viper"
)

func TestConfigFromSDKConfig_ProviderAloneTurnsAIOn(t *testing.T) {
	for name, tc := range map[string]struct {
		vars    map[string]interface{}
		on      bool
		ignored []string
	}{
		"nothing set":      {vars: map[string]interface{}{}},
		"leftover tokens":  {vars: map[string]interface{}{"ai_max_tokens": 100}, ignored: []string{"ai_max_tokens"}},
		"leftover timeout": {vars: map[string]interface{}{"ai_timeout": "5s"}, ignored: []string{"ai_timeout"}},
		"empty opts out":   {vars: map[string]interface{}{"ai_provider": "", "ai_model": "m"}},
		"none opts out":    {vars: map[string]interface{}{"ai_provider": "None", "ai_model": "m"}},
		"provider set":     {vars: map[string]interface{}{"ai_provider": "openai"}, on: true},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			config := sdkconfig.Config{Vars: tc.vars}

			_, on, err := ConfigFromSDKConfig(config)

			if err != nil || on != tc.on {
				t.Errorf("got on=%t, err=%v, want on=%t", on, err, tc.on)
			}
			if got := IgnoredSettings(config); !slices.Equal(got, tc.ignored) {
				t.Errorf("IgnoredSettings = %v, want %v", got, tc.ignored)
			}
		})
	}
}

func TestConfigValidate_KeyNeededOnlyForTheVendorEndpoint(t *testing.T) {
	config := Config{Provider: "openai", Model: "m"}
	if err := config.Validate(); err == nil {
		t.Error("expected an error without a key or a base URL")
	}
	config.BaseURL = "http://localhost:11434/v1"
	if err := config.Validate(); err != nil {
		t.Errorf("a custom base URL needs no key: %v", err)
	}
}
