package ai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"

	"github.com/privateerproj/privateer-sdk/ai"
	"github.com/privateerproj/privateer-sdk/config"
)

// NewClient builds a client from a plugin's ai_* settings. This example points
// ai_base_url at a local server that speaks the OpenAI chat completions
// protocol, which is how a local model or a gateway is used, and needs no
// ai_api_key.
func ExampleNewClient() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":"cmpl-1","model":"llama3","choices":[{"message":{"content":"Looks fine."},"finish_reason":"stop"}]}`))
	}))
	defer server.Close()

	client, err := ai.NewClient(config.Config{Vars: map[string]interface{}{
		"ai_provider": "openai",
		"ai_model":    "llama3",
		"ai_base_url": server.URL,
	}})
	if err != nil {
		panic(err)
	}

	response, err := client.Analyze(context.Background(), "Summarize.", "some material", nil)
	if err != nil {
		panic(err)
	}
	fmt.Println(response.Text)
	fmt.Println(response.Metadata.Provider, response.Metadata.Model)
	// Output:
	// Looks fine.
	// openai llama3
}

// With no ai_provider, AI is off and there is no client: a nil client and no
// error, which Assist reports as a skipped step.
func ExampleNewClient_off() {
	client, err := ai.NewClient(config.Config{Vars: map[string]interface{}{"ai_model": "gpt-4o-mini"}})
	fmt.Println(client == nil, err)
	// Output: true <nil>
}

// CheckConfig finds a broken AI setup before a run starts, so it fails there and
// not halfway through, after the evidence has been collected.
func ExampleCheckConfig() {
	fmt.Println(ai.CheckConfig(config.Config{Vars: map[string]interface{}{"ai_provider": "openai", "ai_api_key": "k"}}))
	fmt.Println(ai.CheckConfig(config.Config{Vars: map[string]interface{}{"ai_model": "typo-only"}}))
	// Output:
	// ai model is required
	// <nil>
}
