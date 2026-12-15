package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// testProvider stands in for a concrete adapter identity; provider tests must
// not import adapter packages (they import this one).
const testProvider Provider = "openai"

func TestBaseNewJSONRequest_AppliesOptions(t *testing.T) {
	base := NewBase(testProvider, Config{}, "https://example.com/v1")
	req, err := base.NewJSONRequest(
		context.Background(),
		http.MethodPost,
		"/responses",
		map[string]string{"prompt": "hello"},
		RequestOptions{
			Headers: map[string]string{"Authorization": "Bearer test-key"},
			Query:   url.Values{"key": []string{"abc123"}},
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if req.URL.String() != "https://example.com/v1/responses?key=abc123" {
		t.Fatalf("unexpected request URL: %s", req.URL.String())
	}
	if got := req.Header.Get("Authorization"); got != "Bearer test-key" {
		t.Fatalf("unexpected authorization header: %s", got)
	}
	if got := req.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("unexpected content type: %s", got)
	}
	var body map[string]string
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		t.Fatalf("decode request body: %v", err)
	}
	if body["prompt"] != "hello" {
		t.Fatalf("unexpected body content: %#v", body)
	}
}

// NewBase must normalize the config itself: adapter constructors are exported
// and callable with a raw config, so the registry's normalization cannot be
// assumed. A zero Timeout reaching http.Client would mean no timeout at all.
func TestNewBase_NormalizesConfig(t *testing.T) {
	base := NewBase(testProvider, Config{Provider: " OpenAI ", APIKey: " key "}, "https://example.com/v1")
	if base.Config.Timeout != defaultTimeout {
		t.Errorf("Timeout = %v, want default %v", base.Config.Timeout, defaultTimeout)
	}
	if base.Config.MaxTokens != defaultMaxTokens {
		t.Errorf("MaxTokens = %d, want default %d", base.Config.MaxTokens, defaultMaxTokens)
	}
	if base.Config.Provider != "openai" || base.Config.APIKey != "key" {
		t.Errorf("Provider/APIKey = %q/%q, want trimmed and lowercased", base.Config.Provider, base.Config.APIKey)
	}
	if base.httpClient == nil || base.httpClient.Timeout != defaultTimeout {
		t.Errorf("httpClient timeout = %v, want %v", base.httpClient.Timeout, defaultTimeout)
	}
}

func TestNormalizeBaseURL(t *testing.T) {
	if got := normalizeBaseURL(" https://api.example.com/v1/ ", "https://default.example.com"); got != "https://api.example.com/v1" {
		t.Fatalf("unexpected normalized url: %s", got)
	}
	if got := normalizeBaseURL("", "https://default.example.com"); got != "https://default.example.com" {
		t.Fatalf("unexpected default url: %s", got)
	}
}

func TestValidateStructuredSchema(t *testing.T) {
	if err := ValidateStructuredSchema(testProvider, nil); err != nil {
		t.Fatalf("unexpected nil schema error: %v", err)
	}
	if err := ValidateStructuredSchema(testProvider, &Schema{Name: "schema-without-body"}); err == nil {
		t.Fatal("expected missing schema body error")
	}
	if err := ValidateStructuredSchema(testProvider, &Schema{Value: json.RawMessage(`{"type":"object"}`)}); err != nil {
		t.Fatalf("unexpected error for nameless schema: %v", err)
	}
	if err := ValidateStructuredSchema(testProvider, &Schema{Name: "assessment_result", Value: json.RawMessage(`{"type":"object"}`)}); err != nil {
		t.Fatalf("unexpected valid schema error: %v", err)
	}
}

func TestParseStructuredOutput(t *testing.T) {
	raw, err := ParseStructuredOutput(testProvider, "  {\"verdict\":\"PASS\"}  ")
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if string(raw) != `{"verdict":"PASS"}` {
		t.Fatalf("unexpected parsed content: %s", raw)
	}

	_, err = ParseStructuredOutput(testProvider, "not-json")
	if err == nil {
		t.Fatal("expected invalid json error")
	}
	var aiErr *Error
	if !errors.As(err, &aiErr) {
		t.Fatalf("expected *Error, got %T", err)
	}
	if aiErr.Kind != ErrorKindInvalidResponse {
		t.Fatalf("unexpected error kind: %s", aiErr.Kind)
	}
	if !strings.Contains(aiErr.Error(), "openai structured response") {
		t.Fatalf("unexpected error message: %s", aiErr.Error())
	}
}

// serve returns a Base that talks to a server answering every request with h.
func serve(t *testing.T, h http.HandlerFunc) Base {
	t.Helper()
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	return NewBase(testProvider, Config{APIKey: "k"}, server.URL)
}

func doRequest(t *testing.T, base Base) ([]byte, *http.Response, error) {
	t.Helper()
	req, err := base.NewJSONRequest(context.Background(), http.MethodPost, "/x", map[string]string{}, RequestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return base.Do(req)
}

func TestBaseDo_ReadsAResponseUpToTheLimit(t *testing.T) {
	want := bytes.Repeat([]byte("a"), int(MaxResponseBytes))
	base := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(want) })

	body, resp, err := doRequest(t, base)
	if err != nil {
		t.Fatalf("Do() = %v, want a response of exactly the limit read whole", err)
	}
	if !bytes.Equal(body, want) || resp.StatusCode != http.StatusOK {
		t.Errorf("got %d bytes and status %d, want %d bytes and 200", len(body), resp.StatusCode, len(want))
	}
}

// A response past the limit is an invalid response, not a truncated one: cut
// short it would decode as garbage and be reported as a JSON error.
func TestBaseDo_RefusesAResponseOverTheLimit(t *testing.T) {
	base := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		chunk := bytes.Repeat([]byte("a"), 1<<20)
		for i := 0; i < 12; i++ { // 12 MiB against an 8 MiB limit
			if _, err := w.Write(chunk); err != nil {
				return // the client stopped reading, which is what we want
			}
		}
	})

	body, _, err := doRequest(t, base)
	if err == nil {
		t.Fatalf("Do() returned %d bytes, want an error for a response over the limit", len(body))
	}
	var perr *Error
	if !errors.As(err, &perr) || perr.Kind != ErrorKindInvalidResponse || perr.Provider != testProvider {
		t.Fatalf("Do() error = %#v, want an invalid response error for the provider", err)
	}
	if !strings.Contains(err.Error(), "8388608 byte limit") {
		t.Errorf("error %q does not state the limit", err)
	}
	if body != nil {
		t.Errorf("Do() returned %d bytes of a refused response", len(body))
	}
}

// The status of a refused response is still available to the caller.
func TestBaseDo_OverTheLimitKeepsTheResponseForItsStatus(t *testing.T) {
	base := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write(bytes.Repeat([]byte("<html>"), 3<<20))
	})
	_, resp, err := doRequest(t, base)
	if err == nil || resp == nil || resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("got resp=%v err=%v, want the 502 response alongside the error", resp, err)
	}
}
