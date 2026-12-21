package publish

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gemaraproj/grc-store-clientkit/hub"
)

// The plugin sync answers specific to staging each get a message saying what
// happened to the staged upload and what to do; other hub errors pass through.
func TestSyncError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   []string
	}{
		{"size cap", http.StatusRequestEntityTooLarge, `{"error":"body_too_large","detail":"over"}`,
			[]string{"over the hub's plugin version cap", "512 MiB", "64 blobs", "deleted the staged upload", "body_too_large"}},
		{"immutable", http.StatusConflict, `{"error":"plugin_version_immutable","detail":"taken"}`,
			[]string{"already published with different content", "new version", "deleted the staged upload"}},
		{"slot refused after retries", http.StatusServiceUnavailable, `{"error":"registry_error","detail":"busy"}`,
			[]string{"could not promote", "kept for about 24 hours", "re-run the publish"}},
		{"other code passes through", http.StatusUnprocessableEntity, `{"error":"plugin_signer_mismatch","detail":"pinned"}`,
			[]string{"hub sync:", "plugin_signer_mismatch"}},
		{"other 409 passes through", http.StatusConflict, `{"error":"registry_diverged","detail":"x"}`,
			[]string{"hub sync:", "registry_diverged"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := hub.New(srv.URL, "b")
			var ans syncAnswer
			ans.watch(c)
			err := syncError(c.SyncPlugin(context.Background(), "acme", "hello", "1.0.0"), &ans, "acme/hello", "1.0.0")
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error missing %q: %v", want, err)
				}
			}
			if strings.Contains(tc.body, "registry_diverged") && strings.Contains(err.Error(), "already published") {
				t.Errorf("a 409 with another code must not read as immutable: %v", err)
			}
		})
	}
}

func TestSyncError_NoAnswer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // connection refused
	c := hub.New(url, "b")
	var ans syncAnswer
	ans.watch(c)
	err := syncError(c.SyncPlugin(context.Background(), "acme", "hello", "1.0.0"), &ans, "acme/hello", "1.0.0")
	if !strings.Contains(err.Error(), "no answer from the hub") || !strings.Contains(err.Error(), "re-run the publish") {
		t.Errorf("transport failure: %v", err)
	}
}

// A missing bearer or a cancelled publish is not a hub that went quiet.
func TestSyncError_NotNoAnswer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	for name, run := range map[string]func(*hub.Client) error{
		"no bearer": func(*hub.Client) error {
			return hub.New(srv.URL, "").SyncPlugin(context.Background(), "acme", "hello", "1.0.0")
		},
		"cancelled": func(c *hub.Client) error { return c.SyncPlugin(ctx, "acme", "hello", "1.0.0") },
	} {
		c := hub.New(srv.URL, "b")
		var ans syncAnswer
		ans.watch(c)
		if err := syncError(run(c), &ans, "acme/hello", "1.0.0"); strings.Contains(err.Error(), "no answer from the hub") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The hub client's timeout is raised to cover a plugin promotion,
// whatever the clientkit default.
func TestSyncAnswerWatch_Timeout(t *testing.T) {
	c := hub.New("http://hub.invalid", "b")
	var ans syncAnswer
	ans.watch(c)
	if c.HTTP.Timeout < pluginSyncTimeout {
		t.Errorf("timeout = %s, want at least %s", c.HTTP.Timeout, pluginSyncTimeout)
	}
}

func TestSyncError_Unauthorized(t *testing.T) {
	err := syncError(hub.ErrUnauthorized, &syncAnswer{status: http.StatusUnauthorized}, "acme/hello", "1.0.0")
	if !errors.Is(err, hub.ErrUnauthorized) || strings.Contains(err.Error(), "no answer") {
		t.Errorf("401: %v", err)
	}
}
