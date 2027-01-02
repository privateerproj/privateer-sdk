package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

const (
	benchmarkProcessMode = "PRIVATEER_TEST_BENCHMARK_PROCESS"
	benchmarkProcessDir  = "PRIVATEER_TEST_BENCHMARK_DIR"
	benchmarkTarget      = "test-target"
	benchmarkPlugin      = "benchmark-test-plugin"
	benchmarkProgress    = "plugin stdout progress"
	benchmarkWarning     = "plugin stderr warning"

	// benchmarkInterruptMode serves benchmarkInterruptPlugin, and runs the
	// benchmark command with a context SIGINT cancels.
	benchmarkInterruptMode = "interrupt"
	// benchmarkStepTime is how long benchmarkInterruptPlugin's run lasts
	// when nothing interrupts it.
	benchmarkStepTime = 5 * time.Second
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(benchPluginEnv); mode != "" {
		os.Exit(serveBenchPlugin(mode))
	}
	if os.Getenv(benchmarkConcurrentState) != "" {
		os.Exit(runConcurrentBenchmarkProcess())
	}
	if mode := os.Getenv(benchmarkProcessMode); mode != "" {
		handshake := shared.GetHandshakeConfig()
		if os.Getenv(handshake.MagicCookieKey) == handshake.MagicCookieValue {
			var plugin shared.Pluginer = benchmarkStreamPlugin{}
			if mode == benchmarkInterruptMode {
				plugin = benchmarkInterruptPlugin{}
			}
			shared.Serve(benchmarkPlugin, &shared.ServeOpts{Plugin: plugin})
			return
		}
		cmd := GetBenchmarkCmd(func() Writer { return benchmarkProcessWriter{os.Stdout} })
		args := []string{os.Args[0], "--target", benchmarkTarget, "--write-directory", os.Getenv(benchmarkProcessDir)}
		if mode == "json" {
			args = append(args, "--json")
		}
		cmd.SetArgs(args)
		if mode == benchmarkInterruptMode {
			// Cancel the command's context on SIGINT, as pvtr does for run.
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
			err := cmd.ExecuteContext(ctx)
			stop()
			os.Exit(ExitCode(err))
		}
		if err := cmd.Execute(); err != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type benchmarkProcessWriter struct{ *os.File }

func (benchmarkProcessWriter) Flush() error { return nil }

type benchmarkStreamPlugin struct{}

func (benchmarkStreamPlugin) Start() (int, error) {
	// Exceed the stream buffers so some output must reach the harness before
	// the RPC returns and the harness starts shutting down the plugin.
	padding := strings.Repeat("x", 512<<10)
	if _, err := fmt.Fprintln(os.Stdout, benchmarkProgress, padding); err != nil {
		return InternalError, err
	}
	if _, err := fmt.Fprintln(os.Stderr, benchmarkWarning, padding); err != nil {
		return InternalError, err
	}
	report := pluginkit.BenchmarkReport{
		Schema: pluginkit.BenchmarkSchema, PluginName: benchmarkPlugin,
		ServiceName: benchmarkTarget, TotalDurationNs: 1000,
	}
	data, err := json.Marshal(report)
	if err != nil {
		return InternalError, err
	}
	dir := filepath.Join(os.Getenv(benchmarkProcessDir), benchmarkTarget)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return InternalError, err
	}
	if err := os.WriteFile(filepath.Join(dir, pluginkit.BenchmarkFileName), data, 0o600); err != nil {
		return InternalError, err
	}
	return TestPass, nil
}

func TestBenchmarkProcess_PluginProgressStreams(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"json", "text"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin)
			handshake := shared.GetHandshakeConfig()
			cmd.Env = append(os.Environ(), benchmarkProcessMode+"="+mode, benchmarkProcessDir+"="+t.TempDir(),
				handshake.MagicCookieKey+"=", "GORACE=atexit_sleep_ms=0")
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("benchmark command: %v, stderr tail %q", err, tailOf(stderr.Bytes(), 200))
			}
			if !strings.Contains(stderr.String(), benchmarkWarning) {
				t.Error("plugin stderr warning was lost")
			}
			if mode == "text" {
				if !strings.Contains(stdout.String(), benchmarkProgress) || !strings.Contains(stdout.String(), "Benchmark: "+benchmarkPlugin) {
					t.Error("text mode must keep plugin progress and the benchmark summary on stdout")
				}
				return
			}
			if !strings.Contains(stderr.String(), benchmarkProgress) {
				t.Error("JSON mode must route plugin progress to stderr")
			}
			var report pluginkit.BenchmarkReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatalf("stdout is not one JSON report: %v", err)
			}
			if report.Schema != pluginkit.BenchmarkSchema || report.PluginName != benchmarkPlugin || report.ServiceName != benchmarkTarget {
				t.Errorf("unexpected benchmark report: %+v", report)
			}
		})
	}
}

func tailOf(data []byte, n int) []byte {
	return data[max(len(data)-n, 0):]
}

// benchmarkInterruptPlugin stands in for a plugin built with this SDK: it
// records that its run started, then stops early when interrupted, recording
// that it reverted its changes, as pluginkit does. Uninterrupted, it runs for
// benchmarkStepTime.
type benchmarkInterruptPlugin struct{}

func (benchmarkInterruptPlugin) Start() (int, error) {
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	defer signal.Stop(interrupted)
	dir := os.Getenv(benchmarkProcessDir)
	if err := os.WriteFile(filepath.Join(dir, "pid"), []byte(fmt.Sprint(os.Getpid())), 0o600); err != nil {
		return InternalError, err
	}
	if err := os.WriteFile(filepath.Join(dir, "busy"), nil, 0o600); err != nil {
		return InternalError, err
	}
	select {
	case <-interrupted:
		if err := os.WriteFile(filepath.Join(dir, "reverted"), nil, 0o600); err != nil {
			return InternalError, err
		}
		return Aborted, nil
	case <-time.After(benchmarkStepTime):
		return TestPass, nil
	}
}

// Interrupting the benchmark asks the plugin to stop and waits for it, as pvtr
// run does, instead of leaving it running after the harness exits.
func TestBenchmarkProcess_InterruptStopsThePlugin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send an interrupt to another process")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	handshake := shared.GetHandshakeConfig()
	cmd.Env = append(os.Environ(), benchmarkProcessMode+"="+benchmarkInterruptMode, benchmarkProcessDir+"="+dir,
		handshake.MagicCookieKey+"=", "GORACE=atexit_sleep_ms=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	busy := filepath.Join(dir, "busy")
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(busy); err == nil {
			break
		}
		if time.Since(start) > 10*time.Second {
			_ = cmd.Process.Kill()
			t.Fatalf("the plugin never started its run; stderr tail %q", tailOf(stderr.Bytes(), 400))
		}
	}

	interruptedAt := time.Now()
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	if elapsed := time.Since(interruptedAt); elapsed >= benchmarkStepTime {
		t.Errorf("the benchmark took %v after the interrupt, as long as an uninterrupted run", elapsed)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != Aborted {
		t.Errorf("exit = %v, want code %d (Aborted); stderr tail %q", err, Aborted, tailOf(stderr.Bytes(), 400))
	}
	if !strings.Contains(stderr.String(), "benchmark interrupted") {
		t.Errorf("stderr does not say the benchmark was interrupted: %q", tailOf(stderr.Bytes(), 400))
	}
	if _, err := os.Stat(filepath.Join(dir, "reverted")); err != nil {
		t.Errorf("the plugin did not stop and revert before the benchmark exited: %v", err)
	}
	pidText, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if _, err := fmt.Sscan(string(pidText), &pid); err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); processAlive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Since(start) > 2*time.Second {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
			t.Fatalf("plugin process %d is still running after the benchmark exited", pid)
		}
	}
}

// processAlive reports whether a process with pid exists. Signal 0 checks
// for the process without signalling it; the test that uses this does not
// run on Windows.
func processAlive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

// A benchmark cancelled before the plugin's run starts does not start it.
func TestRunBenchmark_CancelledBeforeStart(t *testing.T) {
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	// The plugin process is this test binary, serving benchmarkStreamPlugin,
	// which writes a report as soon as its run starts.
	t.Setenv(benchmarkProcessMode, "json")
	t.Setenv(benchmarkProcessDir, dir)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	report, code, err := runBenchmark(ctx, bin, benchmarkTarget, dir, false, 0, io.Discard)
	if report != nil {
		t.Errorf("want no report, got %+v", report)
	}
	var exitErr *ExitCodeError
	if code != Aborted || !errors.As(err, &exitErr) || exitErr.Code != Aborted {
		t.Errorf("got code %d, err %v; want Aborted", code, err)
	}
	if _, err := os.Stat(filepath.Join(dir, benchmarkTarget, pluginkit.BenchmarkFileName)); !os.IsNotExist(err) {
		t.Errorf("the plugin's run started although the benchmark was cancelled: %v", err)
	}
}
