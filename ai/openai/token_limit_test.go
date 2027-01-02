package openai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/ai/provider"
)

// roundTripFunc answers a request without a network, so a test can use
// OpenAI's own base URL.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// reasoningModel answers the way GPT-5 and the o-series do on OpenAI's API: a
// request carrying max_tokens is refused with a 400. It records the last body.
func reasoningModel(body *map[string]any) roundTripFunc {
	return func(r *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		*body = map[string]any{}
		if err := json.Unmarshal(raw, body); err != nil {
			return nil, err
		}
		status, answer := http.StatusOK, `{"id":"1","model":"gpt-5-mini","choices":[{"finish_reason":"stop","message":{"content":"ok"}}]}`
		if _, sent := (*body)["max_tokens"]; sent {
			status, answer = http.StatusBadRequest, `{"error":{"message":"Unsupported parameter: 'max_tokens' is not supported with this model. Use 'max_completion_tokens' instead."}}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(answer)), Request: r}, nil
	}
}

func TestAnalyze_OpenAIReasoningModelAcceptsTheRequest(t *testing.T) {
	for _, baseURL := range []string{"", "/", "https://api.openai.com/v1", "https://API.openai.com/v1/", "https://eu.api.openai.com/v1"} {
		t.Run("base URL "+baseURL, func(t *testing.T) {
			var body map[string]any
			client := newTestClient(provider.Config{
				Provider:   Provider,
				APIKey:     "test-key",
				Model:      "gpt-5-mini",
				BaseURL:    baseURL,
				MaxTokens:  2048,
				HTTPClient: &http.Client{Transport: reasoningModel(&body)},
			})
			response, err := client.Analyze(context.Background(), "prompt", "content", nil)
			if err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			if response.Text != "ok" {
				t.Errorf("text = %q, want ok", response.Text)
			}
			if got := body["max_completion_tokens"]; got != float64(2048) {
				t.Errorf("max_completion_tokens = %v, want 2048", got)
			}
		})
	}
}

// A server that only speaks the same API may not know max_completion_tokens,
// so it keeps getting the field it always got, and only that one.
func TestAnalyze_OtherEndpointsKeepMaxTokens(t *testing.T) {
	for _, baseURL := range []string{"http://localhost:11434/v1", "https://gateway.example.com/openai/v1", "https://api.openai.com.example.com/v1", "https://notapi.openai.com/v1"} {
		t.Run(baseURL, func(t *testing.T) {
			var body map[string]any
			client := newTestClient(provider.Config{
				Provider:   Provider,
				Model:      "llama3.1",
				BaseURL:    baseURL,
				MaxTokens:  2048,
				HTTPClient: &http.Client{Transport: reasoningModel(&body)},
			})
			_, _ = client.Analyze(context.Background(), "prompt", "content", nil)
			if got := body["max_tokens"]; got != float64(2048) {
				t.Errorf("max_tokens = %v, want 2048", got)
			}
			if got, sent := body["max_completion_tokens"]; sent {
				t.Errorf("max_completion_tokens = %v, want it left out", got)
			}
		})
	}
}
