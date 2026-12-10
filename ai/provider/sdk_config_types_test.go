package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdkconfig "github.com/privateerproj/privateer-sdk/config"
	"github.com/spf13/viper"
)

// ai_max_tokens set in a JSON or TOML config, or only through the
// environment, is read as the number it is. Before, only a YAML int worked:
// JSON gave "must be an int, got float64", TOML "got int64", and the
// environment "got string".
func TestConfigFromSDKConfig_MaxTokensFromEverySource(t *testing.T) {
	for _, tc := range []struct {
		name, file, body string
		env              map[string]string
	}{
		{name: "yaml vars", file: "config.yaml", body: "vars:\n  ai_max_tokens: 2048\n"},
		{name: "json vars", file: "config.json", body: `{"vars": {"ai_max_tokens": 2048}}`},
		{name: "toml vars", file: "config.toml", body: "[vars]\nai_max_tokens = 2048\n"},
		{name: "json top level", file: "config.json", body: `{"ai_max_tokens": 2048}`},
		{name: "toml top level", file: "config.toml", body: "ai_max_tokens = 2048\n"},
		{name: "json target vars", file: "config.json", body: `{"targets": {"svc": {"vars": {"ai_max_tokens": 2048}}}}`},
		{name: "environment only", file: "config.yaml", body: "vars: {}\n", env: map[string]string{"PVTR_VARS_AI_MAX_TOKENS": "2048"}},
		{name: "target environment only", file: "config.yaml", body: "targets:\n  svc:\n    vars: {}\n", env: map[string]string{"PVTR_TARGETS_SVC_VARS_AI_MAX_TOKENS": "2048"}},
		{name: "environment over json", file: "config.json", body: `{"vars": {"ai_max_tokens": 1}}`, env: map[string]string{"PVTR_VARS_AI_MAX_TOKENS": "2048"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			path := filepath.Join(t.TempDir(), tc.file)
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			viper.SetConfigFile(path)
			if err := viper.ReadInConfig(); err != nil {
				t.Fatal(err)
			}
			viper.Set("service", "svc")
			viper.Set("ai_provider", "openai")
			viper.Set("ai_model", "gpt-4o-mini")
			viper.Set("ai_api_key", "test-key")

			aiConfig, configured, err := ConfigFromSDKConfig(sdkconfig.NewConfig(nil))
			if err != nil || !configured {
				t.Fatalf("configured = %v, err = %v", configured, err)
			}
			if aiConfig.MaxTokens != 2048 {
				t.Errorf("MaxTokens = %d, want 2048", aiConfig.MaxTokens)
			}
		})
	}
}

func TestConfigFromSDKConfig_MaxTokensMalformed(t *testing.T) {
	for _, tc := range []struct {
		value interface{}
		typ   string
	}{
		{"lots", "string"},
		{"20.5", "string"},
		{2048.5, "float64"},
		{true, "bool"},
		{[]interface{}{2048}, "[]interface {}"},
	} {
		viper.Reset()
		_, _, err := ConfigFromSDKConfig(sdkconfig.Config{Vars: map[string]interface{}{
			"ai_provider": "openai", "ai_model": "m", "ai_api_key": "k", "ai_max_tokens": tc.value,
		}})
		if err == nil || !strings.Contains(err.Error(), "ai_max_tokens must be an int, got "+tc.typ) {
			t.Errorf("ai_max_tokens = %#v: err = %v", tc.value, err)
		}
	}
	viper.Reset()
}
