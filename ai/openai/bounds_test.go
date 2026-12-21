package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/ai/provider"
	"github.com/privateerproj/privateer-sdk/internal/aitext"
)

func analyzeAgainst(t *testing.T, h http.HandlerFunc) (*provider.AnalyzeResponse, error) {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	client := newTestClient(provider.Config{Provider: Provider, APIKey: "test-key", Model: "gpt-4o-mini", BaseURL: server.URL})
	return client.Analyze(context.Background(), "prompt", "content", nil)
}

func providerError(t *testing.T, err error) *provider.Error {
	t.Helper()
	var aiErr *provider.Error
	if !errors.As(err, &aiErr) {
		t.Fatalf("got %T (%v), want *provider.Error", err, err)
	}
	return aiErr
}

// A gateway in front of the provider answers a failure with a page, not JSON.
// The whole page must not become the error message.
func TestAnalyze_GatewayPageBecomesOneBoundedLine(t *testing.T) {
	page := "<html>\n<head><title>502 Bad Gateway</title></head>\n<body>\n" + strings.Repeat("<p>upstream unavailable</p>\n", 4000) + "</body>\n</html>\n"
	_, err := analyzeAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(page))
	})

	aiErr := providerError(t, err)
	if aiErr.Kind != provider.ErrorKindProviderError || aiErr.StatusCode != http.StatusBadGateway {
		t.Errorf("got kind %s status %d, want provider_error 502", aiErr.Kind, aiErr.StatusCode)
	}
	if !strings.Contains(aiErr.Message, "502 Bad Gateway") {
		t.Errorf("message %q lost the start of the page", aiErr.Message)
	}
	if strings.ContainsAny(aiErr.Message, "\n\r\t") {
		t.Errorf("message %q is not one line", aiErr.Message)
	}
	if len(aiErr.Message) > aitext.MaxErrorTextBytes+len("…") {
		t.Errorf("message is %d bytes, want at most %d", len(aiErr.Message), aitext.MaxErrorTextBytes+len("…"))
	}
}

// A message the provider put in its JSON error is text from outside too.
func TestAnalyze_ProviderMessageHasNoTerminalEscapes(t *testing.T) {
	_, err := analyzeAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down\u001b[2J\u001b[31m\nretry later"}}`))
	})

	aiErr := providerError(t, err)
	if aiErr.Kind != provider.ErrorKindRateLimited {
		t.Errorf("kind = %s, want rate_limited", aiErr.Kind)
	}
	if strings.ContainsAny(aiErr.Message, "\x1b\n") {
		t.Errorf("message %q holds a control character", aiErr.Message)
	}
	if !strings.HasPrefix(aiErr.Message, "slow down") || !strings.HasSuffix(aiErr.Message, "retry later") {
		t.Errorf("message = %q, want the provider's words kept", aiErr.Message)
	}
}

func TestAnalyze_LongProviderMessageIsCut(t *testing.T) {
	_, err := analyzeAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"` + strings.Repeat("a", 5000) + `"}}`))
	})

	aiErr := providerError(t, err)
	if aiErr.Kind != provider.ErrorKindInvalidRequest {
		t.Errorf("kind = %s, want invalid_request", aiErr.Kind)
	}
	if len(aiErr.Message) > aitext.MaxErrorTextBytes+len("…") || !strings.HasSuffix(aiErr.Message, "…") {
		t.Errorf("message is %d bytes ending %q, want it cut at %d with an ellipsis", len(aiErr.Message), aiErr.Message[len(aiErr.Message)-4:], aitext.MaxErrorTextBytes)
	}
}

// A provider message that is only whitespace falls back to the status line.
func TestAnalyze_BlankProviderBodyFallsBackToTheStatus(t *testing.T) {
	_, err := analyzeAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(" \n\t\n"))
	})
	if aiErr := providerError(t, err); aiErr.Message != "openai returned status 503" {
		t.Errorf("message = %q, want the status fallback", aiErr.Message)
	}
}

// A successful response that never ends is refused, not buffered.
func TestAnalyze_EndlessSuccessIsAnInvalidResponse(t *testing.T) {
	_, err := analyzeAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		chunk := bytes.Repeat([]byte(" "), 1<<20)
		for i := 0; i < 16; i++ {
			if _, werr := w.Write(chunk); werr != nil {
				return
			}
		}
	})

	aiErr := providerError(t, err)
	if aiErr.Kind != provider.ErrorKindInvalidResponse {
		t.Errorf("kind = %s, want invalid_response", aiErr.Kind)
	}
	if !strings.Contains(aiErr.Message, "byte limit") {
		t.Errorf("message %q does not say the response was too large", aiErr.Message)
	}
}

// A refusal arrives with HTTP 200, so its text is bounded by the response limit
// and not by the error path above. It is still text from outside: it must be
// one clean line like every other message taken from a response.
func TestAnalyze_RefusalBecomesOneBoundedLine(t *testing.T) {
	refusal := "I can't help\nwith that.\u001b[2J\u001b[31m\r\n\t" + strings.Repeat("because. ", 2000)
	quoted, err := json.Marshal(refusal)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":` + string(quoted) + `}}]}`
	response, err := analyzeAgainst(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})

	if response != nil {
		t.Errorf("response = %+v, want none", response)
	}
	aiErr := providerError(t, err)
	if aiErr.Kind != provider.ErrorKindProviderError {
		t.Errorf("kind = %s, want provider_error", aiErr.Kind)
	}
	if !strings.HasPrefix(aiErr.Message, "openai declined the request: I can't help with that.") {
		t.Errorf("message %q lost the start of the refusal", aiErr.Message)
	}
	if strings.ContainsAny(aiErr.Message, "\n\r\t\x1b") {
		t.Errorf("message %q is not one line free of control characters", aiErr.Message)
	}
	if max := len("openai declined the request: ") + aitext.MaxErrorTextBytes + len("…"); len(aiErr.Message) > max || !strings.HasSuffix(aiErr.Message, "…") {
		t.Errorf("message is %d bytes ending %q, want it cut at %d with an ellipsis", len(aiErr.Message), aiErr.Message[len(aiErr.Message)-4:], max)
	}
}
