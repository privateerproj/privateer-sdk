package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// stallingServer answers each request the way stall says, then blocks until
// the test ends or ten seconds pass, so a call that is not cut short fails the
// test by its time instead of hanging it.
func stallingServer(t *testing.T, stall func(w http.ResponseWriter)) string {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		stall(w)
		select {
		case <-release:
		case <-time.After(10 * time.Second):
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	return server.URL
}

// sendsNothing holds back the response headers.
func sendsNothing(http.ResponseWriter) {}

// stopsMidBody sends the headers and the start of a body, then stops.
func stopsMidBody(w http.ResponseWriter) {
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, `{"id":`)
	w.(http.Flusher).Flush()
}

// timedDo runs do and fails the test when the call was not cut short.
func timedDo(t *testing.T, ctx context.Context, config Config) error {
	t.Helper()
	start := time.Now()
	_, _, err := do(t, ctx, config)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("Do returned after %v, want it cut short", elapsed)
	}
	return err
}

func TestBaseDo_TimeoutBoundsAnInjectedClient(t *testing.T) {
	for name, stall := range map[string]func(http.ResponseWriter){
		"before the headers": sendsNothing,
		"inside the body":    stopsMidBody,
	} {
		t.Run(name, func(t *testing.T) {
			url := stallingServer(t, stall)
			// A client wrapped for tracing or a proxy usually sets no Timeout.
			client := &http.Client{Transport: http.DefaultTransport}

			err := timedDo(t, context.Background(), Config{BaseURL: url, Timeout: 50 * time.Millisecond, HTTPClient: client})

			if got := asError(t, err); got.Kind != ErrorKindTimeout {
				t.Errorf("kind = %s, want %s: %v", got.Kind, ErrorKindTimeout, err)
			}
		})
	}
}

func TestBaseDo_BodyCutOffByTimeoutIsATimeout(t *testing.T) {
	url := stallingServer(t, stopsMidBody)

	err := timedDo(t, context.Background(), Config{BaseURL: url, Timeout: 50 * time.Millisecond})

	if got := asError(t, err); got.Kind != ErrorKindTimeout {
		t.Errorf("kind = %s, want %s: %v", got.Kind, ErrorKindTimeout, err)
	}
}

func TestBaseDo_BodyCutOffByTheCallerIsATimeout(t *testing.T) {
	url := stallingServer(t, stopsMidBody)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)

	err := timedDo(t, ctx, Config{BaseURL: url, Timeout: time.Minute})

	got := asError(t, err)
	if got.Kind != ErrorKindTimeout {
		t.Errorf("kind = %s, want %s: %v", got.Kind, ErrorKindTimeout, err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancellation kept", err)
	}
}

// The deadline Do sets never extends one that is already shorter.
func TestBaseDo_ShorterDeadlinesStillApply(t *testing.T) {
	t.Run("the caller's", func(t *testing.T) {
		url := stallingServer(t, sendsNothing)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		err := timedDo(t, ctx, Config{BaseURL: url, Timeout: time.Minute})

		if got := asError(t, err); got.Kind != ErrorKindTimeout || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("kind = %s, err = %v, want a timeout from the caller's deadline", got.Kind, err)
		}
	})

	t.Run("the injected client's", func(t *testing.T) {
		url := stallingServer(t, sendsNothing)
		client := &http.Client{Timeout: 50 * time.Millisecond}

		err := timedDo(t, context.Background(), Config{BaseURL: url, Timeout: time.Minute, HTTPClient: client})

		if got := asError(t, err); got.Kind != ErrorKindTimeout {
			t.Errorf("kind = %s, want %s: %v", got.Kind, ErrorKindTimeout, err)
		}
	})
}

// The deadline must not cut off a response that arrived in time: Do reads the
// whole body before it returns, so nothing is read after the context ends.
func TestBaseDo_ResponseInTimeIsReadWhole(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	client := &http.Client{Transport: http.DefaultTransport}

	body, resp, err := do(t, context.Background(), Config{BaseURL: server.URL, Timeout: time.Minute, HTTPClient: client})

	if err != nil || string(body) != `{"ok":true}` || resp.StatusCode != http.StatusOK {
		t.Errorf("body = %q, err = %v", body, err)
	}
}
