package openai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/ai/provider"
)

// analyzeBody runs Analyze against a server that answers 200 with body.
func analyzeBody(t *testing.T, body string, schema *provider.Schema) (*provider.AnalyzeResponse, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client := newTestClient(provider.Config{Provider: Provider, APIKey: "k", Model: "m", BaseURL: server.URL})
	return client.Analyze(context.Background(), "prompt", "content", schema)
}

func assertErrorKind(t *testing.T, err error, kind provider.ErrorKind, message string) {
	t.Helper()
	var normalized *provider.Error
	if !errors.As(err, &normalized) {
		t.Fatalf("err = %v, want a *provider.Error", err)
	}
	if normalized.Kind != kind || !strings.Contains(normalized.Message, message) {
		t.Errorf("got %s %q, want %s containing %q", normalized.Kind, normalized.Message, kind, message)
	}
}

func TestAnalyze_Refusal(t *testing.T) {
	const body = `{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":"I cannot help with that."}}]}`
	for name, schema := range map[string]*provider.Schema{
		"text":       nil,
		"structured": {Name: "verdict", Value: []byte(`{"type":"object"}`)},
	} {
		t.Run(name, func(t *testing.T) {
			response, err := analyzeBody(t, body, schema)

			if response != nil {
				t.Errorf("response = %+v, want none", response)
			}
			assertErrorKind(t, err, provider.ErrorKindProviderError, "I cannot help with that.")
		})
	}
}

// An empty answer is not an answer, as in the Anthropic adapter.
func TestAnalyze_EmptyText(t *testing.T) {
	for name, tc := range map[string]struct{ body, message string }{
		"null content":  {`{"choices":[{"finish_reason":"stop","message":{"content":null}}]}`, "did not include any text content"},
		"blank content": {`{"choices":[{"finish_reason":"content_filter","message":{"content":"  "}}]}`, "did not include any text content"},
		"cut off":       {`{"choices":[{"finish_reason":"length","message":{"content":""}}]}`, "increase ai_max_tokens"},
	} {
		t.Run(name, func(t *testing.T) {
			response, err := analyzeBody(t, tc.body, nil)

			if response != nil {
				t.Errorf("response = %+v, want none", response)
			}
			assertErrorKind(t, err, provider.ErrorKindInvalidResponse, tc.message)
		})
	}
}
