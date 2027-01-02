package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// lockBuffer is a Writer that a waiting lock and the test can share.
type lockBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockBuffer) Flush() error { return nil }

func (b *lockBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(b.String(), text); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("output never said %q: %q", text, b.String())
		}
	}
}

// runLockSetup makes runs write to a directory that does not exist yet.
func runLockSetup(t *testing.T) (dir string) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	dir = filepath.Join(t.TempDir(), "results")
	viper.Set("write", true)
	viper.Set("write-directory", dir)
	return dir
}

func readyPlugins(targets ...string) []*PluginPkg {
	var plugins []*PluginPkg
	for _, target := range targets {
		plugins = append(plugins, &PluginPkg{Name: "acme/tool", ServiceTarget: target, Installed: true, Requested: true})
	}
	return plugins
}

// mustLock locks the targets' outputs, failing if it has to wait long.
func mustLock(t *testing.T, w Writer, targets ...string) (release func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	release, err := lockRunOutputs(ctx, w, readyPlugins(targets...))
	if err != nil {
		t.Fatalf("locking %v: %v", targets, err)
	}
	return release
}

// requireHeld fails unless a run of target has to wait.
func requireHeld(t *testing.T, target string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*runLockRetry)
	defer cancel()
	release, err := lockRunOutputs(ctx, &lockBuffer{}, readyPlugins(target))
	release()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want a run of %s to wait", err, target)
	}
}

// A run interrupted while it waits gives back what it already holds.
func TestLockRunOutputs_CancelledWhileWaiting(t *testing.T) {
	runLockSetup(t)
	var out lockBuffer
	defer mustLock(t, &out, "b")()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		release, err := lockRunOutputs(ctx, &out, readyPlugins("a", "b"))
		release()
		done <- err
	}()
	out.waitFor(t, "Waiting for another run")
	requireHeld(t, "a")
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want the cancellation", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the cancelled run is still waiting")
	}
	mustLock(t, &out, "a")()
	if n := strings.Count(out.String(), "\n"); n != 1 {
		t.Errorf("want one waiting line, got %d: %q", n, out.String())
	}
}

// Two runs listing the same targets in opposite orders both finish.
func TestLockRunOutputs_OppositeOrders(t *testing.T) {
	runLockSetup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, targets := range [][]string{{"a", "b"}, {"b", "a"}} {
		wg.Go(func() {
			for range 20 {
				release, err := lockRunOutputs(ctx, &lockBuffer{}, readyPlugins(targets...))
				release()
				if err != nil {
					t.Errorf("locking %v: %v", targets, err)
					return
				}
			}
		})
	}
	wg.Wait()
}

// Targets that share a directory are locked once, so a run does not wait for
// itself, and either name keeps another run out.
func TestLockRunOutputs_SharedDirectory(t *testing.T) {
	for name, tc := range map[string]struct {
		targets []string
		setUp   func(t *testing.T, dir string)
	}{
		"same safe file name": {targets: []string{"owner/repo", "owner_repo"}},
		"symlink": {targets: []string{"alias", "real"}, setUp: func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "real"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("real", filepath.Join(dir, "alias")); err != nil {
				t.Skipf("creating symlink: %v", err)
			}
		}},
		"names that differ only in case": {targets: []string{"alias", "Real"}, setUp: func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "Real"), 0o755); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "REAL")); err != nil {
				t.Skip("the file system is case-sensitive")
			}
			if err := os.Symlink("REAL", filepath.Join(dir, "alias")); err != nil {
				t.Skipf("creating symlink: %v", err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := runLockSetup(t)
			if tc.setUp != nil {
				tc.setUp(t, dir)
			}
			var out lockBuffer
			release := mustLock(t, &out, tc.targets...)
			defer release()
			if got := out.String(); got != "" {
				t.Errorf("the run waited for itself: %q", got)
			}
			for _, target := range tc.targets {
				requireHeld(t, target)
			}
		})
	}
}

// A directory that cannot be locked is reported and does not stop the run.
func TestLockRunOutputs_CannotLock(t *testing.T) {
	for name, setUp := range map[string]func(t *testing.T, target string) error{
		"lock file is a directory": func(t *testing.T, target string) error {
			return os.Mkdir(filepath.Join(target, runLockFilename), 0o755)
		},
		"directory allows no new files": func(t *testing.T, target string) error {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("directory permissions do not stop this user")
			}
			return os.Chmod(target, 0o555)
		},
		"target is a file": func(t *testing.T, target string) error {
			return errors.Join(os.Remove(target), os.WriteFile(target, nil, 0o600))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := runLockSetup(t)
			target := filepath.Join(dir, "svc")
			if err := errors.Join(os.MkdirAll(target, 0o755), setUp(t, target)); err != nil {
				t.Fatal(err)
			}
			var out lockBuffer
			defer mustLock(t, &out, "svc", "other")()
			if got := out.String(); strings.Count(got, "Warning: ") != 1 || !strings.Contains(got, "svc") {
				t.Errorf("want one warning naming the target, got %q", got)
			}
			requireHeld(t, "other")
		})
	}
}

// Run holds the outputs while its plugins run, asks for the plugins once, and
// releases the outputs afterwards.
func TestRun_HoldsOutputs(t *testing.T) {
	runLockSetup(t)
	viper.Set("target", "SVC") // targets match in any case
	calls := 0
	plugins := readyPlugins("svc", "other")
	plugins[0].Path = filepath.Join(t.TempDir(), "no-such-plugin")
	getPlugins := func() []*PluginPkg { calls++; return plugins }

	release := mustLock(t, &lockBuffer{}, "svc")
	var out lockBuffer
	done := make(chan int, 1)
	go func() { done <- Run(t.Context(), &out, hclog.NewNullLogger(), getPlugins) }()
	out.waitFor(t, "Waiting for another run")
	release()
	select {
	case code := <-done:
		if code == TestPass || code == Aborted {
			t.Errorf("Run = %d, want the failure to start the plugin", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run is still waiting after the outputs were released")
	}
	if calls != 1 {
		t.Errorf("getPlugins was called %d times, want once", calls)
	}
	mustLock(t, &out, "svc")()
}

// A plugin told to benchmark writes its report with writes off.
func TestLockRunOutputs_BenchmarkWithWritesOff(t *testing.T) {
	runLockSetup(t)
	viper.Set("write", false)
	viper.Set("benchmark", true)
	defer mustLock(t, &lockBuffer{}, "svc")()
	requireHeld(t, "svc")
}

// A benchmark interrupted while a run holds its directory starts no plugin and
// keeps the previous report, and one that cannot lock the directory stops.
func TestRunBenchmark_RunLock(t *testing.T) {
	setUp := func(t *testing.T) (dir, report string) {
		dir = runLockSetup(t)
		report = filepath.Join(dir, "svc", pluginkit.BenchmarkFileName)
		if err := errors.Join(os.MkdirAll(filepath.Dir(report), 0o755), os.WriteFile(report, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		return dir, report
	}
	check := func(t *testing.T, ctx context.Context, dir, report string, want int, message string) {
		t.Helper()
		_, code, err := runBenchmark(ctx, "unused-plugin", "svc", dir, false, io.Discard)
		if code != want || err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("code = %d, err = %v; want %d and %q", code, err, want, message)
		}
		if _, err := os.Stat(report); err != nil {
			t.Errorf("the previous report was removed: %v", err)
		}
	}
	t.Run("interrupted", func(t *testing.T) {
		dir, report := setUp(t)
		defer mustLock(t, &lockBuffer{}, "svc")()
		ctx, cancel := context.WithTimeout(t.Context(), 4*runLockRetry)
		defer cancel()
		check(t, ctx, dir, report, Aborted, "benchmark interrupted")
	})
	t.Run("cannot lock", func(t *testing.T) {
		dir, report := setUp(t)
		if err := os.Mkdir(filepath.Join(dir, "svc", runLockFilename), 0o755); err != nil {
			t.Fatal(err)
		}
		check(t, t.Context(), dir, report, InternalError, "not a regular file")
	})
}

// A run that writes nothing, or that is about to be refused, does not wait and
// creates no directory.
func TestRun_TakesNoLock(t *testing.T) {
	refused := readyPlugins("svc", "bad")
	refused[1].Error = fmt.Errorf("%w: modified", command.ErrPluginVerification)
	missing := readyPlugins("svc", "bad")
	missing[1].Installed = false
	unrequested := readyPlugins("svc")
	unrequested[0].Requested = false
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	for name, tc := range map[string]struct {
		ctx     context.Context
		setting string // viper key to change
		value   any
		plugins []*PluginPkg
		want    int
	}{
		"a plugin was refused": {plugins: refused, want: BadUsage},
		"a plugin is missing":  {plugins: missing, want: BadUsage},
		"nothing is requested": {plugins: unrequested, want: NoTests},
		"unknown target":       {setting: "target", value: "typo", plugins: readyPlugins("svc"), want: BadUsage},
		"already cancelled":    {ctx: cancelled, plugins: readyPlugins("svc"), want: Aborted},
		"writes are off":       {ctx: cancelled, setting: "write", value: false, plugins: readyPlugins("svc"), want: Aborted},
		"no write directory":   {ctx: cancelled, setting: "write-directory", value: "", plugins: readyPlugins("svc"), want: Aborted},
	} {
		t.Run(name, func(t *testing.T) {
			dir := runLockSetup(t)
			if tc.setting != "" {
				viper.Set(tc.setting, tc.value)
			}
			ctx := tc.ctx
			if ctx == nil {
				ctx = t.Context()
			}
			if code := Run(ctx, &lockBuffer{}, hclog.NewNullLogger(), func() []*PluginPkg { return tc.plugins }); code != tc.want {
				t.Errorf("Run = %d, want %d", code, tc.want)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the write directory was created: %v", err)
			}
		})
	}
}
