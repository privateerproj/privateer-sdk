package provider

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// TestClassifyTransportError_ContextCanceled locks in the behavior that a
// cancelled request context maps to ErrorKindTimeout, so callers branching on
// Kind never retry a request the user explicitly cancelled. See PR #218 review
// discussion: https://github.com/privateerproj/privateer-sdk/pull/218#discussion_r3327923013
func TestClassifyTransportError_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := classifyTransportError(testProvider, ctx.Err())
	if err == nil {
		t.Fatal("expected non-nil error from classifyTransportError")
	}

	var aiErr *Error
	if !errors.As(err, &aiErr) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	if aiErr.Kind != ErrorKindTimeout {
		t.Errorf("Kind = %q, want %q", aiErr.Kind, ErrorKindTimeout)
	}
	if aiErr.Provider != testProvider {
		t.Errorf("Provider = %q, want %q", aiErr.Provider, testProvider)
	}
	if !errors.Is(aiErr, context.Canceled) {
		t.Errorf("errors.Is(err, context.Canceled) = false; underlying error not preserved: %v", aiErr.Err)
	}
}

// TestClassifyTransportError_ContextDeadlineExceeded is the deadline-side
// counterpart to TestClassifyTransportError_ContextCanceled and pins the
// existing DeadlineExceeded -> Timeout mapping so neither branch regresses.
func TestClassifyTransportError_ContextDeadlineExceeded(t *testing.T) {
	err := classifyTransportError(testProvider, context.DeadlineExceeded)

	var aiErr *Error
	if !errors.As(err, &aiErr) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	if aiErr.Kind != ErrorKindTimeout {
		t.Errorf("Kind = %q, want %q", aiErr.Kind, ErrorKindTimeout)
	}
	if !errors.Is(aiErr, context.DeadlineExceeded) {
		t.Errorf("errors.Is(err, context.DeadlineExceeded) = false; underlying error not preserved: %v", aiErr.Err)
	}
}

func TestErrorText(t *testing.T) {
	long := strings.Repeat("x", MaxErrorTextBytes+100)
	multibyte := strings.Repeat("é", MaxErrorTextBytes) // two bytes each
	for _, tc := range []struct {
		name, in, want string
	}{
		{"plain message", "invalid api key", "invalid api key"},
		{"surrounding space", "  rate limited \n", "rate limited"},
		{"empty", "", ""},
		{"only whitespace", " \n\t ", ""},
		{"lines become one", "line one\nline two\r\n\tline three", "line one line two line three"},
		{"html page", "<html>\n<head><title>502 Bad Gateway</title></head>\n<body>\n<center><h1>502</h1></center>\n</body>\n</html>\n",
			"<html> <head><title>502 Bad Gateway</title></head> <body> <center><h1>502</h1></center> </body> </html>"},
		{"ansi escape", "\x1b[2J\x1b[31mred\x1b[0m", "[2J [31mred [0m"},
		{"bell and nul", "a\x07b\x00c", "a b c"},
		{"invalid utf-8", "ok\xff\xfebad", "okbad"},
		{"exactly at the limit", strings.Repeat("y", MaxErrorTextBytes), strings.Repeat("y", MaxErrorTextBytes)},
		{"one over the limit", strings.Repeat("y", MaxErrorTextBytes+1), strings.Repeat("y", MaxErrorTextBytes) + "…"},
		{"long", long, long[:MaxErrorTextBytes] + "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ErrorText(tc.in); got != tc.want {
				t.Errorf("ErrorText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}

	// A cut never splits a character: the result is valid UTF-8 and no longer
	// than the limit plus the ellipsis.
	got := ErrorText(multibyte)
	if !utf8.ValidString(got) {
		t.Errorf("ErrorText of multibyte text is not valid UTF-8: %q", got)
	}
	if !strings.HasSuffix(got, "…") || len(got) > MaxErrorTextBytes+len("…") {
		t.Errorf("ErrorText of multibyte text = %d bytes ending %q, want at most %d ending in an ellipsis", len(got), got[len(got)-4:], MaxErrorTextBytes+len("…"))
	}
}

// Whatever a provider sends, the text is one line of bounded size.
func FuzzErrorText(f *testing.F) {
	for _, seed := range []string{"", "plain", "a\nb", "\x1b[31m", "\xff", strings.Repeat("é", 400), "<html>\n</html>"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got := ErrorText(in)
		if !utf8.ValidString(got) {
			t.Fatalf("ErrorText(%q) = %q is not valid UTF-8", in, got)
		}
		if len(got) > MaxErrorTextBytes+len("…") {
			t.Fatalf("ErrorText(%q) is %d bytes", in, len(got))
		}
		for _, r := range got {
			if r == '\n' || r == '\r' || r == '\t' || unicode.IsControl(r) {
				t.Fatalf("ErrorText(%q) = %q holds the control character %q", in, got, r)
			}
		}
		if again := ErrorText(got); again != got {
			t.Fatalf("ErrorText is not idempotent on %q: %q then %q", in, got, again)
		}
	})
}
