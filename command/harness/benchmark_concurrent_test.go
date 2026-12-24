package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

const (
	benchmarkConcurrentState  = "PRIVATEER_TEST_BENCHMARK_STATE"
	benchmarkConcurrentTarget = "PRIVATEER_TEST_BENCHMARK_TARGET"
	benchmarkConcurrentPlugin = "PRIVATEER_TEST_BENCHMARK_PLUGIN"
	benchmarkConcurrentGate   = "PRIVATEER_TEST_BENCHMARK_GATE"
	benchmarkConcurrentReport = "PRIVATEER_TEST_BENCHMARK_REPORT"
	benchmarkProcessTimeout   = 15 * time.Second
)

// runConcurrentBenchmarkProcess runs the real Cobra command in a separate
// harness process. go-plugin re-executes the same test binary as the plugin.
func runConcurrentBenchmarkProcess() int {
	state := os.Getenv(benchmarkConcurrentState)
	outputDir := os.Getenv(benchmarkProcessDir)
	target := os.Getenv(benchmarkConcurrentTarget)
	plugin := concurrentBenchmarkPlugin{
		state: state, outputDir: outputDir, target: target,
		name:       os.Getenv(benchmarkConcurrentPlugin),
		gate:       os.Getenv(benchmarkConcurrentGate),
		omitReport: os.Getenv(benchmarkConcurrentReport) == "omit",
	}
	handshake := shared.GetHandshakeConfig()
	if os.Getenv(handshake.MagicCookieKey) == handshake.MagicCookieValue {
		shared.Serve(plugin.name, &shared.ServeOpts{Plugin: plugin})
		return TestPass
	}

	ctx, cancel := context.WithTimeout(context.Background(), benchmarkProcessTimeout)
	defer cancel()
	go func() {
		if waitForBenchmarkMarker(ctx, filepath.Join(state, "cancel")) == nil {
			cancel()
		}
	}()
	observed := &observedBenchmarkContext{
		Context: ctx,
		marker:  filepath.Join(state, "context-observed"),
	}
	cmd := GetBenchmarkCmd(func() Writer { return benchmarkProcessWriter{os.Stdout} })
	cmd.SetArgs([]string{os.Args[0], "--target", target, "--write-directory", outputDir, "--json"})
	return ExitCode(cmd.ExecuteContext(observed))
}

// During lock contention the first Done call comes after a failed lock
// attempt. Without the lock it comes after the stale report has been removed,
// when runBenchmark registers its plugin interrupt callback. The marker lets
// the test examine the shared report at that point without a scheduling delay.
type observedBenchmarkContext struct {
	context.Context
	marker string
	once   sync.Once
}

func (ctx *observedBenchmarkContext) Done() <-chan struct{} {
	ctx.once.Do(func() {
		if err := os.WriteFile(ctx.marker, nil, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	})
	return ctx.Context.Done()
}

type concurrentBenchmarkPlugin struct {
	state, outputDir, target, name string
	gate                           string
	omitReport                     bool
}

func (p concurrentBenchmarkPlugin) Start() (int, error) {
	if err := os.WriteFile(filepath.Join(p.state, "started"), nil, 0o600); err != nil {
		return InternalError, err
	}
	if p.gate == "before-report" {
		if err := p.waitForRelease(); err != nil {
			return InternalError, err
		}
	}
	if !p.omitReport {
		if err := p.writeReport(); err != nil {
			return InternalError, err
		}
	}
	if err := os.WriteFile(filepath.Join(p.state, "ready"), nil, 0o600); err != nil {
		return InternalError, err
	}
	if p.gate == "after-report" {
		if err := p.waitForRelease(); err != nil {
			return InternalError, err
		}
	}
	return TestPass, nil
}

func (p concurrentBenchmarkPlugin) waitForRelease() error {
	ctx, cancel := context.WithTimeout(context.Background(), benchmarkProcessTimeout)
	defer cancel()
	return waitForBenchmarkMarker(ctx, filepath.Join(p.state, "release"))
}

func (p concurrentBenchmarkPlugin) writeReport() error {
	report := pluginkit.BenchmarkReport{
		Schema: pluginkit.BenchmarkSchema, PluginName: p.name,
		ServiceName: p.target, TotalDurationNs: 1000,
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	dir := filepath.Join(p.outputDir, p.target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, pluginkit.BenchmarkFileName), data, 0o600)
}

func waitForBenchmarkMarker(ctx context.Context, path string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s: %w", filepath.Base(path), ctx.Err())
		case <-ticker.C:
		}
	}
}

type concurrentBenchmarkProcess struct {
	state  string
	stdout bytes.Buffer
	stderr bytes.Buffer
	done   chan struct{}
	err    error
}

func startConcurrentBenchmark(t *testing.T, outputDir, target, name, gate string, omitReport bool) *concurrentBenchmarkProcess {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &concurrentBenchmarkProcess{state: t.TempDir(), done: make(chan struct{})}
	ctx, cancel := context.WithTimeout(t.Context(), 2*benchmarkProcessTimeout)
	cmd := exec.CommandContext(ctx, bin)
	handshake := shared.GetHandshakeConfig()
	reportMode := "write"
	if omitReport {
		reportMode = "omit"
	}
	cmd.Env = append(os.Environ(), handshake.MagicCookieKey+"=", "GORACE=atexit_sleep_ms=0",
		benchmarkConcurrentState+"="+p.state, benchmarkProcessDir+"="+outputDir,
		benchmarkConcurrentTarget+"="+target, benchmarkConcurrentPlugin+"="+name,
		benchmarkConcurrentGate+"="+gate, benchmarkConcurrentReport+"="+reportMode)
	cmd.Stdout, cmd.Stderr = &p.stdout, &p.stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		defer cancel()
		// Release any plugin waiting inside Start, even after a Fatal.
		_ = os.WriteFile(filepath.Join(p.state, "release"), nil, 0o600)
		_ = os.WriteFile(filepath.Join(p.state, "cancel"), nil, 0o600)
		<-p.done
	})
	return p
}

func (p *concurrentBenchmarkProcess) waitFor(t *testing.T, marker string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), benchmarkProcessTimeout/2)
	defer cancel()
	if err := waitForBenchmarkMarker(ctx, filepath.Join(p.state, marker)); err != nil {
		select {
		case <-p.done:
			t.Fatalf("%v; benchmark exited with %v, stderr %q", err, p.err, p.stderr.String())
		default:
			t.Fatal(err)
		}
	}
}

func (p *concurrentBenchmarkProcess) mark(t *testing.T, marker string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(p.state, marker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (p *concurrentBenchmarkProcess) requireReport(t *testing.T, plugin, target string) {
	t.Helper()
	<-p.done
	if p.err != nil {
		t.Fatalf("benchmark failed: %v, stderr %q", p.err, p.stderr.String())
	}
	var report pluginkit.BenchmarkReport
	if err := json.Unmarshal(p.stdout.Bytes(), &report); err != nil {
		t.Fatalf("decoding stdout %q: %v", p.stdout.String(), err)
	}
	if report.PluginName != plugin || report.ServiceName != target || report.WallClockNs <= 0 {
		t.Fatalf("unexpected benchmark report: %+v", report)
	}
}

func (p *concurrentBenchmarkProcess) requireFailure(t *testing.T, code int, message string) {
	t.Helper()
	<-p.done
	var exitErr *exec.ExitError
	if !errors.As(p.err, &exitErr) || exitErr.ExitCode() != code {
		t.Fatalf("benchmark exit = %v, want %d, stderr %q", p.err, code, p.stderr.String())
	}
	if p.stdout.Len() != 0 || !strings.Contains(p.stderr.String(), message) {
		t.Fatalf("unexpected output: stdout %q, stderr %q", p.stdout.String(), p.stderr.String())
	}
}

func requireBenchmarkArtifact(t *testing.T, dir, target, plugin string) {
	t.Helper()
	path := filepath.Join(dir, target, pluginkit.BenchmarkFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading benchmark report for %s: %v", plugin, err)
	}
	var report pluginkit.BenchmarkReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.PluginName != plugin || report.ServiceName != target {
		t.Fatalf("unexpected on-disk report: %+v", report)
	}
}

func TestConcurrentBenchmarkPreservesEachReport(t *testing.T) {
	dir := t.TempDir()
	first := startConcurrentBenchmark(t, dir, benchmarkTarget, "first", "after-report", false)
	first.waitFor(t, "ready")

	second := startConcurrentBenchmark(t, dir, benchmarkTarget, "second", "before-report", false)
	second.waitFor(t, "context-observed")
	// The second command has reached the benchmark. It must leave the first
	// report in place until its owner has read it and stopped the plugin.
	requireBenchmarkArtifact(t, dir, benchmarkTarget, "first")

	first.mark(t, "release")
	first.requireReport(t, "first", benchmarkTarget)
	second.waitFor(t, "started")
	second.mark(t, "release")
	second.requireReport(t, "second", benchmarkTarget)
	requireBenchmarkArtifact(t, dir, benchmarkTarget, "second")
}

func TestConcurrentBenchmarkOlderPluginReleasesOutput(t *testing.T) {
	dir := t.TempDir()
	older := startConcurrentBenchmark(t, dir, benchmarkTarget, "older", "after-report", true)
	older.waitFor(t, "ready")
	current := startConcurrentBenchmark(t, dir, benchmarkTarget, "current", "before-report", false)
	current.waitFor(t, "context-observed")

	older.mark(t, "release")
	older.requireFailure(t, 1, "no benchmark report was found")
	current.waitFor(t, "started")
	current.mark(t, "release")
	current.requireReport(t, "current", benchmarkTarget)
}

func TestConcurrentBenchmarkUnrelatedOutputsCanRunTogether(t *testing.T) {
	for _, name := range []string{"different targets", "different directories"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			first := startConcurrentBenchmark(t, dir, benchmarkTarget, "first", "after-report", false)
			first.waitFor(t, "ready")
			secondDir, secondTarget := dir, benchmarkTarget
			if name == "different targets" {
				secondTarget = "other-target"
			} else {
				secondDir = t.TempDir()
			}

			second := startConcurrentBenchmark(t, secondDir, secondTarget, "second", "", false)
			second.requireReport(t, "second", secondTarget)
			requireBenchmarkArtifact(t, secondDir, secondTarget, "second")
			requireBenchmarkArtifact(t, dir, benchmarkTarget, "first")
			first.mark(t, "release")
			first.requireReport(t, "first", benchmarkTarget)
		})
	}
}

func TestConcurrentBenchmarkCanceledWaiterLeavesOwnerAlone(t *testing.T) {
	dir := t.TempDir()
	first := startConcurrentBenchmark(t, dir, benchmarkTarget, "first", "after-report", false)
	first.waitFor(t, "ready")
	second := startConcurrentBenchmark(t, dir, benchmarkTarget, "second", "before-report", false)
	second.waitFor(t, "context-observed")

	second.mark(t, "cancel")
	second.requireFailure(t, Aborted, "benchmark interrupted")
	if _, err := os.Stat(filepath.Join(second.state, "started")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("canceled command reached the plugin: stat = %v", err)
	}
	requireBenchmarkArtifact(t, dir, benchmarkTarget, "first")
	first.mark(t, "release")
	first.requireReport(t, "first", benchmarkTarget)
}

func TestConcurrentBenchmarkDirectoryAliasesUseSameLock(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating directory symlinks on Windows can require extra privileges")
	}
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "same-output")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	first := startConcurrentBenchmark(t, dir, benchmarkTarget, "first", "after-report", false)
	first.waitFor(t, "ready")
	second := startConcurrentBenchmark(t, alias, benchmarkTarget, "second", "before-report", false)
	second.waitFor(t, "context-observed")
	requireBenchmarkArtifact(t, alias, benchmarkTarget, "first")

	first.mark(t, "release")
	first.requireReport(t, "first", benchmarkTarget)
	second.waitFor(t, "started")
	second.mark(t, "release")
	second.requireReport(t, "second", benchmarkTarget)
	requireBenchmarkArtifact(t, dir, benchmarkTarget, "second")
}
