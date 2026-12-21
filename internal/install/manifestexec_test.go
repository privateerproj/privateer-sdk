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

// countingPlugin is a stub plugin that records one line in the returned file
// per invocation, then runs script.
func countingPlugin(t *testing.T, script string) (plugin, calls string) {
	t.Helper()
	calls = filepath.Join(t.TempDir(), "calls")
	return stubPlugin(t, "echo \"$*\" >> '"+calls+"'\n"+script), calls
}

func invocations(t *testing.T, calls string) []string {
	t.Helper()
	data, err := os.ReadFile(calls)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

// A plugin that hung on --catalogs-only will hang on the full manifest too.
// Asking again would make the caller wait the timeout twice.
func TestReadDeclaredCatalogs_HungPluginIsAskedOnce(t *testing.T) {
	// Long enough for a freshly written script to start and record its call.
	shortenManifestBounds(t, time.Second, 100*time.Millisecond)
	plugin, calls := countingPlugin(t, "sleep 5\n")

	_, err := ReadDeclaredCatalogs(context.Background(), plugin)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want an error matching context.DeadlineExceeded", err)
	}
	if got := invocations(t, calls); !slices.Equal(got, []string{"publish-manifest --catalogs-only"}) {
		t.Errorf("plugin was run as %q, want only publish-manifest --catalogs-only", got)
	}
}

// Once the caller cancels, no further plugin process may be started for them.
func TestReadDeclaredCatalogs_CancelledCallerStartsNothingMore(t *testing.T) {
	shortenManifestBounds(t, 10*time.Second, 100*time.Millisecond)
	plugin, calls := countingPlugin(t, "sleep 5\n")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(time.Second, cancel)

	_, err := ReadDeclaredCatalogs(ctx, plugin)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want an error matching context.Canceled", err)
	}
	if got := invocations(t, calls); len(got) != 1 {
		t.Errorf("plugin was run %d times (%q), want once", len(got), got)
	}
}

// A plugin that rejects the flag still gets the second question, in order.
func TestReadDeclaredCatalogs_RejectedFlagIsRetriedWithoutIt(t *testing.T) {
	plugin, calls := countingPlugin(t, `[ "$2" = "--catalogs-only" ] && { echo "unknown flag" >&2; exit 1; }
echo '`+stubManifest+`'
`)
	got, err := ReadDeclaredCatalogs(context.Background(), plugin)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"acme/cat@v2"}) {
		t.Errorf("got %v, want [acme/cat@v2]", got)
	}
	want := []string{"publish-manifest --catalogs-only", "publish-manifest"}
	if calls := invocations(t, calls); !slices.Equal(calls, want) {
		t.Errorf("plugin was run as %q, want %q", calls, want)
	}
}

// A plugin that prints without end is stopped at the size limit, not left to
// fill memory until the timeout.
func TestRunPublishManifest_StopsEndlessOutput(t *testing.T) {
	shortenManifestBounds(t, 30*time.Second, 100*time.Millisecond)
	plugin := stubPlugin(t, "exec yes '{\"coordinate\":\"acme/p\"}'\n")

	start := time.Now()
	_, err := RunPublishManifest(context.Background(), plugin)
	if !errors.Is(err, errManifestTooLarge) {
		t.Fatalf("got %v, want errManifestTooLarge", err)
	}
	if !strings.Contains(err.Error(), "4194304 bytes") {
		t.Errorf("error %q does not state the limit", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("took %v: the plugin ran on after the limit", elapsed)
	}
}

// What a failing plugin said last is the reason it failed; what it said first
// is usually noise. Only the end of a long stderr goes into the error.
func TestRunPublishManifest_ErrorKeepsTheEndOfStderr(t *testing.T) {
	plugin := stubPlugin(t, "yes 'filler line that is not the reason' | head -n 20000 >&2\necho 'the actual reason' >&2\nexit 3\n")

	_, err := RunPublishManifest(context.Background(), plugin)
	if err == nil || !strings.Contains(err.Error(), "the actual reason") {
		t.Fatalf("got %v, want an error ending with the plugin's last words", err)
	}
	if !strings.Contains(err.Error(), ": ...") {
		t.Errorf("error %q does not show that the start of stderr was dropped", err)
	}
	if len(err.Error()) > maxManifestDetail+200 {
		t.Errorf("error is %d bytes, want the detail capped near %d", len(err.Error()), maxManifestDetail)
	}
}

func TestRunPublishManifest_ShortStderrIsKeptWhole(t *testing.T) {
	plugin := stubPlugin(t, "echo 'plugin declares no grc.store Publisher' >&2\nexit 3\n")

	_, err := RunPublishManifest(context.Background(), plugin)
	if err == nil || !strings.HasSuffix(err.Error(), ": plugin declares no grc.store Publisher") {
		t.Fatalf("got %v, want the whole message after the exit status", err)
	}
}

func TestRunPublishManifest_RejectsOutputThatIsNotJSON(t *testing.T) {
	plugin := stubPlugin(t, "echo 'hello'\n")

	_, err := RunPublishManifest(context.Background(), plugin)
	if err == nil || !strings.Contains(err.Error(), "decoding publish manifest JSON") {
		t.Fatalf("got %v, want a decoding error", err)
	}
}

func TestTailWriter(t *testing.T) {
	w := &tailWriter{max: 5}
	for _, chunk := range []string{"ab", "cd", "efgh"} {
		if n, err := w.Write([]byte(chunk)); n != len(chunk) || err != nil {
			t.Fatalf("Write(%q) = %d, %v; want all of it and no error", chunk, n, err)
		}
	}
	if got := w.detail(); got != "...defgh" {
		t.Errorf("detail() = %q, want %q", got, "...defgh")
	}
	if got := (&tailWriter{max: 5}).detail(); got != "" {
		t.Errorf("detail() of nothing = %q, want empty", got)
	}
}

// A plugin that prints a little past the size limit and exits at once, with a
// helper still holding its output, reports that it printed too much. It must
// not be taken for a plugin that exited cleanly and left its helper behind,
// whose cut-off output would then fail as bad JSON.
func TestRunPublishManifest_OverTheLimitIsNotMistakenForAHelperLeftBehind(t *testing.T) {
	shortenManifestBounds(t, 10*time.Second, 100*time.Millisecond)
	plugin := stubPlugin(t, "sleep 3 &\nhead -c 4194404 /dev/zero | tr '\\0' x\nexit 0\n")

	_, err := RunPublishManifest(context.Background(), plugin)
	if !errors.Is(err, errManifestTooLarge) {
		t.Fatalf("got %v, want errManifestTooLarge", err)
	}
}
