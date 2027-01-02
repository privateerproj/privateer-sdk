package anthropic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/ai/provider"
)

// A client injected for tracing or a proxy usually sets no Timeout of its
// own; Config.Timeout must still bound the call.
func TestAnalyze_TimeoutBoundsAnInjectedClient(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
	}))
	defer server.Close()
	defer close(release)

	client := newTestClient(provider.Config{
		Provider:   Provider,
		APIKey:     "test-key",
		Model:      "claude-opus-4-8",
		BaseURL:    server.URL,
		Timeout:    50 * time.Millisecond,
		HTTPClient: &http.Client{Transport: http.DefaultTransport},
	})

	start := time.Now()
	_, err := client.Analyze(context.Background(), "prompt", "content", nil)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Analyze returned after %v, want it cut short by Timeout", elapsed)
	}
	var aiErr *provider.Error
	if !errors.As(err, &aiErr) || aiErr.Kind != provider.ErrorKindTimeout {
		t.Fatalf("err = %v, want a timeout", err)
	}
}
