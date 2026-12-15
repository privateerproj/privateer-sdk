package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrorKind categorizes provider failures so callers never depend on the exact
// wording or status code a provider returned. See docs/ai-client.md.
type ErrorKind string

const (
	// ErrorKindUnauthorized: credential missing, invalid, or unpermitted.
	ErrorKindUnauthorized ErrorKind = "unauthorized"
	// ErrorKindRateLimited: provider asked us to back off.
	ErrorKindRateLimited ErrorKind = "rate_limited"
	// ErrorKindTimeout: request exceeded Timeout or the context was cancelled.
	ErrorKindTimeout ErrorKind = "timeout"
	// ErrorKindProviderError: catch-all upstream failure (5xx, unknown 4xx).
	ErrorKindProviderError ErrorKind = "provider_error"
	// ErrorKindInvalidRequest: provider rejected the request (400, 422).
	ErrorKindInvalidRequest ErrorKind = "invalid_request"
	// ErrorKindInvalidResponse: provider returned data we could not parse.
	ErrorKindInvalidResponse ErrorKind = "invalid_response"
	// ErrorKindUnsupportedConfig: caller-side config problem (e.g. schema
	// without a Name).
	ErrorKindUnsupportedConfig ErrorKind = "unsupported_config"
)

// Error normalizes provider-specific failures into a uniform type. Callers
// inspect Kind and, when relevant, StatusCode; Err is preserved so
// errors.Is / errors.As reach the underlying error.
type Error struct {
	Kind       ErrorKind
	Provider   Provider
	StatusCode int
	Message    string
	Err        error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("%s error from %s", e.Kind, e.Provider)
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// MaxErrorTextBytes caps the provider-supplied text ErrorText returns.
const MaxErrorTextBytes = 512

// ErrorText returns text a provider (or whatever sits in front of it) sent, as
// one line that is safe to put in an error message. An error message is logged,
// printed and kept in results, and a failing gateway answers with a whole HTML
// page, or text with terminal escape sequences, so ErrorText drops invalid
// UTF-8, turns every run of whitespace and control characters, ANSI escapes
// included, into one space, and cuts what remains at MaxErrorTextBytes on a
// character boundary, ending it with an ellipsis when it cut.
func ErrorText(text string) string {
	text = strings.ToValidUTF8(text, "")
	line := strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(line) <= MaxErrorTextBytes {
		return line
	}
	cut := MaxErrorTextBytes
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + "…"
}

// ClassifyHTTPError maps an upstream HTTP status code into an ErrorKind so
// callers can react to common failure modes without parsing provider messages.
func ClassifyHTTPError(provider Provider, statusCode int, message string) error {
	kind := ErrorKindProviderError
	switch statusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		kind = ErrorKindUnauthorized
	case http.StatusTooManyRequests:
		kind = ErrorKindRateLimited
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		kind = ErrorKindInvalidRequest
	}

	return &Error{
		Kind:       kind,
		Provider:   provider,
		StatusCode: statusCode,
		Message:    message,
	}
}

// classifyTransportError maps Go HTTP client errors into ErrorKinds: context
// deadlines and net.Error timeouts become ErrorKindTimeout, everything else
// ErrorKindProviderError. Err is preserved for errors.Is/As.
func classifyTransportError(provider Provider, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &Error{Kind: ErrorKindTimeout, Provider: provider, Err: err, Message: err.Error()}
	}

	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &Error{Kind: ErrorKindTimeout, Provider: provider, Err: err, Message: err.Error()}
	}

	return &Error{Kind: ErrorKindProviderError, Provider: provider, Err: err, Message: err.Error()}
}
