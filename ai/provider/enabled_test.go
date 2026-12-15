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
		// A bare "ai_provider:" in YAML is a null, and opts out like "".
		"null opts out":      {vars: map[string]interface{}{"ai_provider": nil, "ai_model": "m"}},
		"blanked model":      {vars: map[string]interface{}{"ai_model": ""}},
		"null model":         {vars: map[string]interface{}{"ai_model": nil}},
		"zero tokens":        {vars: map[string]interface{}{"ai_max_tokens": 0}},
		"mistyped model":     {vars: map[string]interface{}{"ai_model": 4}, ignored: []string{"ai_model"}},
		"mistyped tokens":    {vars: map[string]interface{}{"ai_max_tokens": "lots"}, ignored: []string{"ai_max_tokens"}},
		"null settings, on":  {vars: map[string]interface{}{"ai_provider": "openai", "ai_timeout": nil, "ai_max_tokens": nil}, on: true},
		"every setting, off": {vars: map[string]interface{}{"ai_model": "m", "ai_api_key": "k", "ai_base_url": "u"}, ignored: []string{"ai_model", "ai_api_key", "ai_base_url"}},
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

func TestConfigValidate_ASlashIsNotACustomBaseURL(t *testing.T) {
	for _, baseURL := range []string{"/", "//", "  / "} {
		config := Config{Provider: "openai", Model: "m", BaseURL: baseURL}
		if err := config.Validate(); err == nil {
			t.Errorf("BaseURL %q falls back to the vendor URL, so a key is needed", baseURL)
		}
	}
}

// A blank value in a target's vars wins over an inherited one, so it must not be
// reported as ignored; an inherited value still is.
func TestIgnoredSettings_ResolvesLikeConfigFromSDKConfig(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("ai_model", "inherited")
	viper.Set("ai_base_url", "http://localhost")

	got := IgnoredSettings(sdkconfig.Config{Vars: map[string]interface{}{"ai_model": ""}})

	if want := []string{"ai_base_url"}; !slices.Equal(got, want) {
		t.Errorf("IgnoredSettings = %v, want %v", got, want)
	}
}
