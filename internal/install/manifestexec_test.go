package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// shortenManifestBounds makes a hung stub plugin fail the test in milliseconds
// rather than half a minute, and puts the real bounds back afterwards.
func shortenManifestBounds(t *testing.T, timeout, waitDelay time.Duration) {
	t.Helper()
	oldTimeout, oldDelay := manifestExecTimeout, manifestWaitDelay
	manifestExecTimeout, manifestWaitDelay = timeout, waitDelay
	t.Cleanup(func() { manifestExecTimeout, manifestWaitDelay = oldTimeout, oldDelay })
}

const stubManifest = `{"coordinate":"acme/p","license":"MIT","catalogs":["acme/cat@v2"],"evaluates":[]}`

// A plugin that starts a helper keeps that helper holding its stdout. Reading
// the plugin's output must end when the plugin does, not when the helper does.
func TestRunPublishManifest_DoesNotWaitForDescendants(t *testing.T) {
	shortenManifestBounds(t, 10*time.Second, 100*time.Millisecond)
	plugin := stubPlugin(t, "sleep 3 &\necho '"+stubManifest+"'\n")

	start := time.Now()
	m, err := RunPublishManifest(context.Background(), plugin)
	if err != nil {
		t.Fatalf("got %v, want the manifest the plugin printed before exiting", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %v: waited for the helper process instead of the plugin", elapsed)
	}
	if m.Coordinate != "acme/p" || !slices.Equal(m.Catalogs, []string{"acme/cat@v2"}) {
		t.Errorf("got %+v, want the printed manifest", m)
	}
}

// The same helper must not turn a plugin's failure into a wait either: the
// error still names the exit status and what the plugin said.
func TestRunPublishManifest_FailureDoesNotWaitForDescendants(t *testing.T) {
	shortenManifestBounds(t, 10*time.Second, 100*time.Millisecond)
	plugin := stubPlugin(t, "sleep 3 &\necho 'no Publisher' >&2\nexit 3\n")

	start := time.Now()
	_, err := RunPublishManifest(context.Background(), plugin)
	if err == nil || !strings.Contains(err.Error(), "no Publisher") {
		t.Fatalf("got %v, want an error carrying the plugin's message", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %v: waited for the helper process", elapsed)
	}
}

// stubPlugin writes a shell script standing in for a plugin binary.
func stubPlugin(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stub plugins are shell scripts")
	}
	path := filepath.Join(t.TempDir(), "plugin")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadDeclaredCatalogs(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		want    []string
		wantErr string
	}{
		{
			// A current plugin with no Publisher: only --catalogs-only succeeds.
			name: "catalogs-only supported",
			script: `[ "$2" = "--catalogs-only" ] || { echo "no Publisher" >&2; exit 3; }
echo '{"coordinate":"","license":"","catalogs":["openssf/osps-baseline@v1"],"evaluates":null}'`,
			want: []string{"openssf/osps-baseline@v1"},
		},
		{
			// A plugin built before the flag rejects it but has a full manifest.
			name: "older plugin falls back to the full manifest",
			script: `[ "$2" = "--catalogs-only" ] && { echo "unknown flag: --catalogs-only" >&2; exit 1; }
echo '{"coordinate":"acme/p","license":"MIT","catalogs":["acme/cat@v2"],"evaluates":[]}'`,
			want: []string{"acme/cat@v2"},
		},
		{
			// An older plugin with no Publisher fails both ways; the error is
			// the full manifest's, which names what is missing.
			name: "older plugin without Publisher",
			script: `[ "$2" = "--catalogs-only" ] && { echo "unknown flag: --catalogs-only" >&2; exit 1; }
echo "plugin declares no grc.store Publisher" >&2; exit 3`,
			wantErr: "no grc.store Publisher",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadDeclaredCatalogs(context.Background(), stubPlugin(t, tc.script))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want an error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// A plugin that never answers fails with the timeout, not "signal: killed",
// and the error still matches the context error.
func TestRunPublishManifest_HungPluginReportsTimeout(t *testing.T) {
	shortenManifestBounds(t, 200*time.Millisecond, 100*time.Millisecond)
	plugin := stubPlugin(t, "sleep 5\n")

	start := time.Now()
	_, err := RunPublishManifest(context.Background(), plugin)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want an error matching context.DeadlineExceeded", err)
	}
	for _, want := range []string{"plugin publish-manifest", "did not finish within 200ms"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "signal: killed") {
		t.Errorf("error %q leaks the kill signal instead of the reason", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v, want about the timeout", elapsed)
	}
}

// When the caller cancels, the error says the run was cancelled. It must not
// claim the plugin missed a timeout it was never given the chance to miss.
func TestRunPublishManifest_CancelledByCaller(t *testing.T) {
	shortenManifestBounds(t, 10*time.Second, 100*time.Millisecond)
	plugin := stubPlugin(t, "sleep 5\n")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)

	_, err := RunPublishManifest(ctx, plugin)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want an error matching context.Canceled", err)
	}
	if strings.Contains(err.Error(), "did not finish within") {
		t.Errorf("error %q blames a timeout for a cancellation", err)
	}
}

// A deadline the caller set sooner than ours is theirs, not the plugin's
// 30 seconds, so the error must not quote our figure.
func TestRunPublishManifest_CallerDeadlineIsNotOurTimeout(t *testing.T) {
	shortenManifestBounds(t, 10*time.Second, 100*time.Millisecond)
	plugin := stubPlugin(t, "sleep 5\n")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	_, err := RunPublishManifest(ctx, plugin)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want an error matching context.DeadlineExceeded", err)
	}
	if strings.Contains(err.Error(), "did not finish within") {
		t.Errorf("error %q quotes the plugin timeout for the caller's deadline", err)
	}
}
