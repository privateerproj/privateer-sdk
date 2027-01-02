package ai

import (
	"context"
	"strings"
	"testing"

	sdkconfig "github.com/privateerproj/privateer-sdk/config"
)

func vars(kv map[string]interface{}) sdkconfig.Config { return sdkconfig.Config{Vars: kv} }

// CheckConfig builds no request and sends nothing: it says whether the ai_*
// settings could build a client, so a run can refuse a bad configuration before
// it collects any evidence.
func TestCheckConfig(t *testing.T) {
	for _, tc := range []struct {
		name string
		vars map[string]interface{}
		want string // a substring of the error, "" when none
	}{
		{"AI is off with nothing set", nil, ""},
		{"AI is off, whatever else is set", map[string]interface{}{"ai_model": "gpt-4o-mini", "ai_max_tokens": 100}, ""},
		{"a complete configuration", map[string]interface{}{"ai_provider": "openai", "ai_model": "gpt-4o-mini", "ai_api_key": "k"}, ""},
		{"a custom endpoint needs no key", map[string]interface{}{"ai_provider": "openai", "ai_model": "llama3", "ai_base_url": "http://localhost:11434/v1"}, ""},
		{"a provider with no model", map[string]interface{}{"ai_provider": "openai", "ai_api_key": "k"}, "ai model is required"},
		{"the vendor endpoint with no key", map[string]interface{}{"ai_provider": "openai", "ai_model": "gpt-4o-mini"}, "ai api key is required"},
		{"a provider that does not exist", map[string]interface{}{"ai_provider": "nosuch", "ai_model": "m", "ai_api_key": "k"}, `unsupported ai provider "nosuch"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckConfig(vars(tc.vars))
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("CheckConfig = %v, want nil", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("CheckConfig = %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// A provider name is not case sensitive, and a client is built from an explicit
// Config the same way as from a plugin's settings.
func TestNewClientWithAIConfig(t *testing.T) {
	client, err := NewClientWithAIConfig(Config{Provider: " OpenAI ", APIKey: "k", Model: "gpt-4o-mini"})
	if err != nil || client == nil {
		t.Fatalf("NewClientWithAIConfig = %v, %v", client, err)
	}
	if _, err := NewClientWithAIConfig(Config{Provider: "openai", Model: "gpt-4o-mini"}); err == nil {
		t.Error("a config with no key for the vendor endpoint was accepted")
	}
}

// Assist at the root is the same call as in the assist package: a missing client
// is an error the step folds into its result, not a panic.
func TestAssist_NoClientIsAnError(t *testing.T) {
	_, _, err := Assist(context.Background(), nil, Question{Prompt: "p", Material: "m"})
	if err == nil || !strings.Contains(err.Error(), "no client configured") {
		t.Fatalf("Assist with no client = %v, want it to say so", err)
	}
}
