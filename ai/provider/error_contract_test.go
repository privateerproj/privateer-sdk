package provider

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// asError returns err as the normalized *Error callers branch on.
func asError(t *testing.T, err error) *Error {
	t.Helper()
	var normalized *Error
	if !errors.As(err, &normalized) {
		t.Fatalf("err = %v (%T), want *Error", err, err)
	}
	return normalized
}

func TestError_MessageFallbacks(t *testing.T) {
	cause := errors.New("connection reset")
	for name, tc := range map[string]struct {
		err  *Error
		want string
	}{
		"message first":       {err: &Error{Message: "quota exceeded", Err: cause}, want: "quota exceeded"},
		"then the cause":      {err: &Error{Err: cause}, want: "connection reset"},
		"then kind and owner": {err: &Error{Kind: ErrorKindRateLimited, Provider: "openai"}, want: "rate_limited error from openai"},
		"nil":                 {want: "<nil>"},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("%s: Error() = %q, want %q", name, got, tc.want)
		}
	}
	if !errors.Is(&Error{Err: cause}, cause) {
		t.Error("the cause must be reachable with errors.Is")
	}
	var none *Error
	if none.Unwrap() != nil {
		t.Error("a nil *Error unwraps to nil")
	}
}

func TestClassifyHTTPError_Statuses(t *testing.T) {
	for status, kind := range map[int]ErrorKind{
		http.StatusUnauthorized:        ErrorKindUnauthorized,
		http.StatusForbidden:           ErrorKindUnauthorized,
		http.StatusTooManyRequests:     ErrorKindRateLimited,
		http.StatusBadRequest:          ErrorKindInvalidRequest,
		http.StatusUnprocessableEntity: ErrorKindInvalidRequest,
		http.StatusNotFound:            ErrorKindProviderError,
		http.StatusInternalServerError: ErrorKindProviderError,
		http.StatusServiceUnavailable:  ErrorKindProviderError,
	} {
		got := asError(t, ClassifyHTTPError("openai", status, "boom"))
		if got.Kind != kind || got.StatusCode != status || got.Provider != "openai" || got.Message != "boom" {
			t.Errorf("status %d: got %+v, want kind %s", status, got, kind)
		}
	}
}

type timeoutError struct{ timeout bool }

func (e timeoutError) Error() string   { return "network" }
func (e timeoutError) Timeout() bool   { return e.timeout }
func (e timeoutError) Temporary() bool { return false }

var _ net.Error = timeoutError{}

func TestClassifyTransportError_NetworkErrors(t *testing.T) {
	if err := classifyTransportError("openai", nil); err != nil {
		t.Errorf("no error must classify as nil, got %v", err)
	}
	for name, tc := range map[string]struct {
		err  error
		kind ErrorKind
	}{
		"a network timeout": {err: timeoutError{timeout: true}, kind: ErrorKindTimeout},
		"another net error": {err: timeoutError{}, kind: ErrorKindProviderError},
		"any other failure": {err: io.ErrUnexpectedEOF, kind: ErrorKindProviderError},
	} {
		got := asError(t, classifyTransportError("openai", tc.err))
		if got.Kind != tc.kind || !errors.Is(got, tc.err) {
			t.Errorf("%s: kind = %s, cause kept = %t", name, got.Kind, errors.Is(got, tc.err))
		}
	}
}

// do sends a GET through a Base built with config.
func do(t *testing.T, ctx context.Context, config Config) ([]byte, *http.Response, error) {
	t.Helper()
	base := NewBase("openai", config, "http://unused.invalid")
	req, err := base.NewJSONRequest(ctx, http.MethodGet, "/", nil, RequestOptions{})
	if err != nil {
		t.Fatalf("NewJSONRequest: %v", err)
	}
	return base.Do(req)
}

func TestBaseDo(t *testing.T) {
	// A status is not a transport failure: the adapter classifies it, and needs
	// the body to say why.
	t.Run("returns the body of a failure status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, "slow down")
		}))
		defer server.Close()

		body, resp, err := do(t, context.Background(), Config{BaseURL: server.URL})

		if err != nil || string(body) != "slow down" || resp.StatusCode != http.StatusTooManyRequests {
			t.Errorf("body = %q, err = %v", body, err)
		}
	})

	t.Run("Config.Timeout bounds the call", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
		defer server.Close()
		defer close(release)

		_, _, err := do(t, context.Background(), Config{BaseURL: server.URL, Timeout: 50 * time.Millisecond})

		if got := asError(t, err); got.Kind != ErrorKindTimeout {
			t.Errorf("kind = %s, want %s", got.Kind, ErrorKindTimeout)
		}
	})

	t.Run("a refused connection is a provider error", func(t *testing.T) {
		server := httptest.NewServer(http.NotFoundHandler())
		server.Close()

		_, _, err := do(t, context.Background(), Config{BaseURL: server.URL})

		if got := asError(t, err); got.Kind != ErrorKindProviderError || got.Provider != "openai" {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("a cut off body is an invalid response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "half")
		}))
		defer server.Close()

		body, resp, err := do(t, context.Background(), Config{BaseURL: server.URL})

		got := asError(t, err)
		if got.Kind != ErrorKindInvalidResponse || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("kind = %s, err = %v", got.Kind, err)
		}
		if body != nil || resp == nil {
			t.Errorf("want no body and the response for its status, got %q %v", body, resp)
		}
	})

	t.Run("uses the caller's HTTP client", func(t *testing.T) {
		cause := errors.New("blocked by proxy")
		client := &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) { return nil, cause })}

		_, _, err := do(t, context.Background(), Config{HTTPClient: client})

		if !errors.Is(err, cause) {
			t.Errorf("err = %v, want the client's error", err)
		}
	})
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewJSONRequest_Failures(t *testing.T) {
	base := NewBase("anthropic", Config{}, "https://api.example")
	for name, tc := range map[string]struct {
		method  string
		payload any
		want    string
	}{
		"a payload JSON cannot hold": {method: http.MethodPost, payload: make(chan int), want: "marshal anthropic request"},
		"a malformed method":         {method: "BAD METHOD", want: "build anthropic request"},
	} {
		_, err := base.NewJSONRequest(context.Background(), tc.method, "/", tc.payload, RequestOptions{})
		got := asError(t, err)
		if got.Kind != ErrorKindInvalidRequest || got.Err == nil || !strings.HasPrefix(got.Message, tc.want) {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}
