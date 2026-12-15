package pluginkit

import (
	"bytes"
	"strings"
	"testing"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
)

// mobilizeWithAI runs Mobilize over a YAML config and reports the error and
// whether the loader ran. The orchestrator has no catalogs, so a run that passes
// the preflight still fails, at a later step.
func mobilizeWithAI(t *testing.T, yaml string) (loaded bool, err error) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(strings.NewReader(yaml)); err != nil {
		t.Fatal(err)
	}
	viper.Set("write", false)
	viper.Set("service", "one")
	// A named target needs a policy, or the run stops before the AI check.
	viper.Set("policy.catalogs", []string{"cat"})
	viper.Set("policy.applicability", []string{"app"})
	orchestrator := &EvaluationOrchestrator{PluginName: "p"}
	orchestrator.AddLoader(func(*config.Config) (any, error) {
		loaded = true
		return nil, nil
	})
	return loaded, orchestrator.Mobilize()
}

func TestMobilize_RefusesABadAIConfigBeforeLoading(t *testing.T) {
	for name, tc := range map[string]struct{ yaml, want string }{
		"no model":          {"ai_provider: openai", "ai model is required"},
		"no key":            {"{ai_provider: openai, ai_model: m}", "ai api key is required"},
		"slash as base URL": {"{ai_provider: openai, ai_model: m, ai_base_url: /}", "ai api key is required"},
		"unknown provider":  {"{ai_provider: nobody, ai_model: m, ai_api_key: k}", "nobody"},
		"bad timeout":       {"{ai_provider: openai, ai_model: m, ai_api_key: k, ai_timeout: soon}", "invalid ai_timeout"},
	} {
		t.Run(name, func(t *testing.T) {
			loaded, err := mobilizeWithAI(t, tc.yaml)

			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "mob11") {
				t.Errorf("expected mob11 with %q, got %v", tc.want, err)
			}
			if loaded {
				t.Error("the loader ran before the AI config was refused")
			}
		})
	}
}

// A target can opt out of a broken top-level AI config, however it writes it.
func TestMobilize_ATargetCanOptOutOfABadAIConfig(t *testing.T) {
	for name, value := range map[string]string{"none": "none", "empty": `""`, "bare": ""} {
		t.Run(name, func(t *testing.T) {
			_, err := mobilizeWithAI(t, "ai_provider: openai\ntargets:\n  one:\n    vars:\n      ai_provider: "+value+"\n")

			if err == nil || strings.Contains(err.Error(), "mob10") || strings.Contains(err.Error(), "mob11") {
				t.Errorf("expected the run to get past the AI preflight, got %v", err)
			}
		})
	}
}

// Both messages have to show at the default log level.
func TestPreflightAI_LogsWhatItCannotRefuse(t *testing.T) {
	const noKey, ignored = "carry no credential", "these settings are ignored"
	for name, tc := range map[string]struct {
		vars map[string]interface{}
		want string
	}{
		"AI off":          {vars: map[string]interface{}{}},
		"leftover model":  {vars: map[string]interface{}{"ai_model": "m"}, want: ignored},
		"keyless gateway": {vars: map[string]interface{}{"ai_provider": "openai", "ai_model": "m", "ai_base_url": "http://localhost"}, want: noKey},
		"with a key":      {vars: map[string]interface{}{"ai_provider": "openai", "ai_model": "m", "ai_api_key": "k"}},
	} {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			var log bytes.Buffer
			orchestrator := &EvaluationOrchestrator{config: &config.Config{
				Vars:   tc.vars,
				Logger: hclog.New(&hclog.LoggerOptions{Level: hclog.Error, Output: &log}),
			}}

			if err := orchestrator.preflightAI(); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tc.want == "" && log.Len() != 0 {
				t.Errorf("expected no log, got %s", log.String())
			}
			if !strings.Contains(log.String(), tc.want) {
				t.Errorf("expected %q in the log, got %q", tc.want, log.String())
			}
		})
	}
}
