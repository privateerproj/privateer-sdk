package provider_test

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/privateerproj/privateer-sdk/ai/provider"
)

// String renders a config with the credential redacted, so logging a config
// cannot leak the key.
func ExampleConfig_String() {
	config := provider.Config{
		Provider: "openai",
		APIKey:   "sk-live-do-not-print",
		Model:    "gpt-4o-mini",
	}
	fmt.Println(config)
	// Output: {Provider:openai APIKey:<redacted> Model:gpt-4o-mini BaseURL: Timeout:0s MaxTokens:0 HTTPClient:false}
}

// Normalized trims and lowercases the fields and fills in the defaults a zero
// Timeout and MaxTokens stand for.
func ExampleConfig_Normalized() {
	config := provider.Config{Provider: " OpenAI ", APIKey: " key ", Model: " gpt-4o-mini "}.Normalized()
	fmt.Printf("%q %q %q\n", config.Provider, config.APIKey, config.Model)
	fmt.Println(config.Timeout > 0, config.MaxTokens > 0)
	// Output:
	// "openai" "key" "gpt-4o-mini"
	// true true
}

// Validate says what is missing. A custom BaseURL, such as a local model or an
// unauthenticated gateway, needs no key; the vendor's own endpoint does.
func ExampleConfig_Validate() {
	vendor := provider.Config{Provider: "openai", Model: "gpt-4o-mini"}.Normalized()
	fmt.Println(vendor.Validate())

	local := provider.Config{Provider: "openai", Model: "llama3", BaseURL: "http://localhost:11434/v1"}.Normalized()
	fmt.Println(local.Validate())

	noModel := provider.Config{Provider: "openai", APIKey: "key"}.Normalized()
	fmt.Println(noModel.Validate())
	// Output:
	// ai api key is required
	// <nil>
	// ai model is required
}

// ClassifyHTTPError maps a status code to an ErrorKind, so a caller branches on
// what happened and not on a provider's wording.
func ExampleClassifyHTTPError() {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadRequest, http.StatusBadGateway} {
		err := provider.ClassifyHTTPError("openai", status, "provider said no")

		var aiErr *provider.Error
		if errors.As(err, &aiErr) {
			fmt.Printf("%d -> %s\n", aiErr.StatusCode, aiErr.Kind)
		}
	}
	// Output:
	// 401 -> unauthorized
	// 429 -> rate_limited
	// 400 -> invalid_request
	// 502 -> provider_error
}

// A rate limit is worth retrying later; a bad credential is not.
func ExampleError() {
	err := provider.ClassifyHTTPError("openai", http.StatusTooManyRequests, "slow down")

	var aiErr *provider.Error
	if errors.As(err, &aiErr) {
		switch aiErr.Kind {
		case provider.ErrorKindRateLimited:
			fmt.Println("retry later:", aiErr.Message)
		case provider.ErrorKindUnauthorized:
			fmt.Println("fix the credential")
		}
	}
	// Output: retry later: slow down
}

// ConfigFromSDKConfig is how a plugin's ai_* settings become a Config.
// ai_provider alone switches AI on: a leftover ai_model, or a timeout exported
// in the environment, does not.
func ExampleConfigFromSDKConfig_off() {
	_, configured, err := provider.ConfigFromSDKConfig(sdkConfig(map[string]interface{}{
		"ai_model":   "gpt-4o-mini",
		"ai_timeout": (90 * time.Second).String(),
	}))
	fmt.Println(configured, err)
	// Output: false <nil>
}

func ExampleConfigFromSDKConfig_on() {
	config, configured, err := provider.ConfigFromSDKConfig(sdkConfig(map[string]interface{}{
		"ai_provider": "openai",
		"ai_model":    "gpt-4o-mini",
		"ai_api_key":  "sk-test",
	}))
	fmt.Println(configured, err, config.Provider, config.Model)
	// Output: true <nil> openai gpt-4o-mini
}

// With ai_provider set, AI is on, and what is missing is reported by Validate
// instead of falling back silently.
func ExampleConfigFromSDKConfig_misconfigured() {
	config, configured, err := provider.ConfigFromSDKConfig(sdkConfig(map[string]interface{}{
		"ai_provider": "openai",
		"ai_api_key":  "sk-test",
	}))
	fmt.Println(configured, err)
	fmt.Println(config.Normalized().Validate())
	// Output:
	// true <nil>
	// ai model is required
}
