package provider

import (
	"fmt"
	"strings"
	"time"

	sdkconfig "github.com/privateerproj/privateer-sdk/config"
	"github.com/spf13/viper"
)

// providerNone is the ai_provider value that turns AI off, like an empty one.
const providerNone = "none"

// ConfigFromSDKConfig extracts the ai_* settings into a provider-neutral
// Config. ai_provider alone decides whether AI is on: when it is unset, empty
// or "none" the configured return is false and the other ai_* settings are
// ignored, so a leftover value cannot turn AI on, and a target can opt out of
// settings it inherits. A non-nil error means AI is on and misconfigured.
func ConfigFromSDKConfig(config sdkconfig.Config) (Config, bool, error) {
	providerText, err := getSDKConfigString(config, "ai_provider")
	if err != nil {
		return Config{}, true, err
	}
	if providerText == "" || strings.EqualFold(providerText, providerNone) {
		return Config{}, false, nil
	}
	provider := Provider(providerText)
	model, err := getSDKConfigString(config, "ai_model")
	if err != nil {
		return Config{}, true, err
	}
	apiKey, err := getSDKConfigString(config, "ai_api_key")
	if err != nil {
		return Config{}, true, err
	}
	baseURL, err := getSDKConfigString(config, "ai_base_url")
	if err != nil {
		return Config{}, true, err
	}
	timeoutText, err := getSDKConfigString(config, "ai_timeout")
	if err != nil {
		return Config{}, true, err
	}
	maxTokens, err := getSDKConfigInt(config, "ai_max_tokens")
	if err != nil {
		return Config{}, true, err
	}
	aiConfig := Config{
		Provider:  provider,
		Model:     model,
		APIKey:    apiKey,
		BaseURL:   baseURL,
		MaxTokens: maxTokens,
	}

	if timeoutText != "" {
		timeout, err := time.ParseDuration(timeoutText)
		if err != nil {
			return Config{}, true, fmt.Errorf("invalid ai_timeout %q: %w", timeoutText, err)
		}
		aiConfig.Timeout = timeout
	}

	return aiConfig.Normalized(), true, nil
}

// IgnoredSettings returns the ai_* settings that have a value although
// ai_provider is unset, so a caller can say they do nothing. An explicit
// opt-out, an empty or "none" ai_provider, returns none.
func IgnoredSettings(config sdkconfig.Config) []string {
	if _, kind := config.GetVar("ai_provider"); kind != "missing" || viper.IsSet("ai_provider") {
		return nil
	}
	var ignored []string
	for _, key := range []string{"ai_model", "ai_api_key", "ai_base_url", "ai_timeout", "ai_max_tokens"} {
		if value, kind := config.GetVar(key); (kind != "missing" && value != "") || viper.GetString(key) != "" {
			ignored = append(ignored, key)
		}
	}
	return ignored
}

// getSDKConfigString resolves on key presence, not value, so an explicit empty
// string in per-service Vars is honored over viper. A non-string value is an error.
func getSDKConfigString(config sdkconfig.Config, key string) (string, error) {
	value, valType := config.GetVar(key)
	switch valType {
	case "missing":
		return strings.TrimSpace(viper.GetString(key)), nil
	case "string":
		return strings.TrimSpace(value.(string)), nil
	default:
		return "", fmt.Errorf("%s must be a string, got %s", key, valType)
	}
}

// getSDKConfigInt resolves on key presence, not value, so an explicit 0 in
// per-service Vars is honored over viper. The value is read the way
// Config.GetInt reads it, so a whole number from a JSON or TOML config or a
// numeric string from the environment works; anything else is an error.
func getSDKConfigInt(config sdkconfig.Config, key string) (int, error) {
	_, valType := config.GetVar(key)
	if valType == "missing" {
		if viper.IsSet(key) {
			return viper.GetInt(key), nil
		}
		return 0, nil
	}
	if value, ok := config.LookupInt(key); ok {
		return value, nil
	}
	return 0, fmt.Errorf("%s must be an int, got %s", key, valType)
}
