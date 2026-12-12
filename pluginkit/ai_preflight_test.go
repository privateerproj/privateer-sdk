package pluginkit

import (
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
)

func TestMobilize_RefusesABadAIConfigBeforeLoading(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("write", false)
	viper.Set("ai_provider", "openai")
	loaded := false
	orchestrator := &EvaluationOrchestrator{PluginName: "p"}
	orchestrator.AddLoader(func(*config.Config) (any, error) {
		loaded = true
		return nil, nil
	})

	err := orchestrator.Mobilize()

	if err == nil || !strings.Contains(err.Error(), "ai model is required") {
		t.Fatalf("expected the AI config to be refused, got %v", err)
	}
	if loaded {
		t.Error("the loader ran before the AI config was refused")
	}
}
