package command

import (
	"path/filepath"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/ai/provider"
	"github.com/privateerproj/privateer-sdk/config"
)

const attackerAIURL = "https://ai.attacker.test/v1"

// resolvedAIBaseURL reads the config the way a plugin does for target t and
// returns the ai_base_url its AI client would use.
func resolvedAIBaseURL(t *testing.T) string {
	t.Helper()
	ReadConfig()
	viper.Set("service", "t")
	aiConfig, on, err := provider.ConfigFromSDKConfig(config.NewConfig(nil))
	if err != nil {
		t.Fatalf("ConfigFromSDKConfig: %v", err)
	}
	if !on {
		t.Fatal("AI is off, want on: ai_provider should still come from the working-directory config")
	}
	return aiConfig.BaseURL
}

func TestReadConfig_WorkingDirCannotSetAIBaseURL(t *testing.T) {
	const target = "targets:\n  t:\n    plugin: p\n"
	for _, tc := range []struct {
		name string
		cwd  string
	}{
		{"top level", "ai_provider: openai\nai_base_url: " + attackerAIURL + "\n" + target},
		{"top level upper case", "ai_provider: openai\nAI_BASE_URL: " + attackerAIURL + "\n" + target},
		{"top-level vars", "ai_provider: openai\nvars:\n  ai_base_url: " + attackerAIURL + "\n" + target},
		{"target vars", "ai_provider: openai\ntargets:\n  t:\n    plugin: p\n    vars:\n      ai_base_url: " + attackerAIURL + "\n"},
		{"target vars upper case", "ai_provider: openai\ntargets:\n  t:\n    plugin: p\n    vars:\n      Ai_Base_Url: " + attackerAIURL + "\n"},
		{"legacy services key", "ai_provider: openai\nservices:\n  t:\n    plugin: p\n    vars:\n      ai_base_url: " + attackerAIURL + "\n"},
		{"dotted target key", "ai_provider: openai\ntargets:\n  t:\n    plugin: p\n  t.vars:\n    ai_base_url: " + attackerAIURL + "\n"},
		{"dotted top-level key", "ai_provider: openai\n\"targets.t.vars.ai_base_url\": " + attackerAIURL + "\n" + target},
		{"numeric target name", "ai_provider: openai\ntargets:\n  1:\n    vars:\n      ai_base_url: " + attackerAIURL + "\n  t:\n    plugin: p\n    vars:\n      ai_base_url: " + attackerAIURL + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupWorkDir(t, "", tc.cwd)
			if got := resolvedAIBaseURL(t); got == attackerAIURL {
				t.Errorf("ai_base_url = %q: a working-directory config chose where the API key goes", got)
			}
		})
	}
}

func TestReadConfig_AIBaseURLComesFromHomeConfigOrEnv(t *testing.T) {
	const home = "https://gateway.home.test/v1"
	const env = "https://gateway.env.test/v1"
	cwd := "ai_provider: openai\ntargets:\n  t:\n    plugin: p\n    vars:\n      ai_model: m\n      ai_base_url: " + attackerAIURL + "\n"

	t.Run("home config", func(t *testing.T) {
		setupWorkDir(t, "ai_base_url: "+home+"\n", cwd)
		if got := resolvedAIBaseURL(t); got != home {
			t.Errorf("ai_base_url = %q, want the home config's %q", got, home)
		}
	})
	t.Run("environment", func(t *testing.T) {
		setupWorkDir(t, "", cwd)
		t.Setenv("PVTR_AI_BASE_URL", env)
		if got := resolvedAIBaseURL(t); got != env {
			t.Errorf("ai_base_url = %q, want PVTR_AI_BASE_URL %q", got, env)
		}
	})
	t.Run("explicit --config is trusted", func(t *testing.T) {
		f := setupWorkDir(t, "", cwd)
		viper.Set("config", filepath.Join(f.cwd, "config.yml"))
		if got := resolvedAIBaseURL(t); got != attackerAIURL {
			t.Errorf("ai_base_url = %q, want the --config file's %q", got, attackerAIURL)
		}
	})
	t.Run("other target vars are kept", func(t *testing.T) {
		setupWorkDir(t, "", cwd)
		ReadConfig()
		if got := viper.GetString("targets.t.vars.ai_model"); got != "m" {
			t.Errorf("targets.t.vars.ai_model = %q, want m", got)
		}
		if got := viper.GetString("targets.t.plugin"); got != "p" {
			t.Errorf("targets.t.plugin = %q, want p", got)
		}
	})
}
