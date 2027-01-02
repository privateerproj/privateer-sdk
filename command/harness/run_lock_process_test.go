package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/gofrs/flock"
	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

// The tests in this file overlap real runs and benchmarks: each harness is this test binary
// started again with runLockProcess set, and go-plugin starts it once more as
// the plugin, which is built with pluginkit and writes its own results.
const (
	runLockProcess = "PRIVATEER_TEST_RUN_LOCK_PROCESS"
	runLockConfig  = "PRIVATEER_TEST_RUN_LOCK_CONFIG"
	runLockTarget  = "PRIVATEER_TEST_RUN_LOCK_TARGET"
	runLockDir     = "PRIVATEER_TEST_RUN_LOCK_DIR"
	// runLockAlive names a file the plugin process keeps locked until it ends.
	runLockAlive = "PRIVATEER_TEST_RUN_LOCK_ALIVE"

	runLockTimeout = 30 * time.Second

	// What the harness process does, as the value of runLockProcess.
	overlapRun       = "run"
	overlapBenchmark = "benchmark"
)

func runLockProcessMain() int {
	handshake := shared.GetHandshakeConfig()
	if os.Getenv(handshake.MagicCookieKey) == handshake.MagicCookieValue {
		return serveRunLockPlugin()
	}
	target := os.Getenv(runLockTarget)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if os.Getenv(runLockProcess) == overlapBenchmark {
		viper.Set("config", os.Getenv(runLockConfig))
		cmd := GetBenchmarkCmd(func() Writer { return benchmarkProcessWriter{os.Stdout} })
		cmd.SetArgs([]string{os.Args[0], "--target", target, "--write-directory", os.Getenv(runLockDir)})
		return ExitCode(cmd.ExecuteContext(ctx))
	}
	viper.Set("write", true)
	viper.Set("write-directory", os.Getenv(runLockDir))
	cmd := exec.Command(os.Args[0], "--config="+os.Getenv(runLockConfig), "--service="+target)
	cmd.Env = append(os.Environ(), "PVTR_WRITE=true", "PVTR_OUTPUT=yaml", "PVTR_WRITE_DIRECTORY="+os.Getenv(runLockDir))
	plugin := &PluginPkg{Name: "test/run-lock", Path: os.Args[0], ServiceTarget: target, Installed: true, Requested: true, Command: cmd}

	logger := hclog.New(&hclog.LoggerOptions{Output: os.Stderr, Level: hclog.Error})
	return Run(ctx, benchmarkProcessWriter{os.Stdout}, logger, func() []*PluginPkg { return []*PluginPkg{plugin} })
}

// serveRunLockPlugin serves a plugin whose one step creates the file the
// started var names, waits for the file hold_until names, and fails when
// fail_with is set.
func serveRunLockPlugin() int {
	alive := flock.New(os.Getenv(runLockAlive))
	if err := alive.Lock(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return InternalError
	}
	defer func() { _ = alive.Close() }()
	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "run-lock", PluginVersion: "1.0.0"}
	orchestrator.AddLoader(func(cfg *config.Config) (any, error) { return cfg, nil })
	step := func(payload any) (gemara.Result, string, gemara.ConfidenceLevel) {
		cfg := payload.(*config.Config)
		if err := os.WriteFile(cfg.GetString("started"), nil, 0o600); err != nil {
			return gemara.Unknown, err.Error(), gemara.Undetermined
		}
		if path := cfg.GetString("hold_until"); path != "" {
			for deadline := time.Now().Add(runLockTimeout); !runLockFileExists(path) && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
			}
		}
		if message := cfg.GetString("fail_with"); message != "" {
			return gemara.Failed, message, gemara.High
		}
		return gemara.Passed, "the earlier check passed", gemara.High
	}
	err := orchestrator.AddReferenceCatalogs("catalogs", os.DirFS(filepath.Join("..", "testdata", "plugin-process")))
	if err == nil {
		err = orchestrator.AddEvaluationSuite("process-catalog", nil, map[string][]gemara.AssessmentStep{"PROC.C01.TR01": {step}})
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return InternalError
	}
	cmd := command.NewPluginCommands("run-lock", "1.0.0", "abc1234", "2026-01-01T00:00:00Z", orchestrator)
	cmd.SetArgs(os.Args[1:])
	if err := cmd.Execute(); err != nil {
		return BadUsage
	}
	return TestPass
}

func runLockFileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// overlappingRun is a harness process running one target.
type overlappingRun struct {
	cmd     *exec.Cmd
	output  string // path of the file it writes stdout and stderr to
	started string // created once its plugin's step runs
	release string // the step of a held run waits for this file
}

// startOverlappingRun starts a run of target that writes to dir. A held run
// goes on until finish; one with failWith fails with that message.
func startOverlappingRun(t *testing.T, dir, target string, held bool, failWith string) *overlappingRun {
	t.Helper()
	return startOverlapping(t, overlapRun, dir, target, held, failWith)
}

// startOverlapping is startOverlappingRun for a run or a benchmark.
func startOverlapping(t *testing.T, mode, dir, target string, held bool, failWith string) *overlappingRun {
	t.Helper()
	tmp := t.TempDir()
	run := &overlappingRun{
		output:  filepath.Join(tmp, "output"),
		started: filepath.Join(tmp, "started"),
		release: filepath.Join(tmp, "release"),
	}
	vars := fmt.Sprintf("      started: %q\n", run.started)
	if held {
		vars += fmt.Sprintf("      hold_until: %q\n", run.release)
	}
	if failWith != "" {
		vars += fmt.Sprintf("      fail_with: %q\n", failWith)
	}
	cfg := filepath.Join(tmp, "config.yml")
	content := fmt.Sprintf("targets:\n  %q:\n    plugin: test/run-lock\n    policy:\n      catalogs: [process-catalog]\n      applicability: [default]\n    vars:\n%s", target, vars)
	if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// A file, not a buffer: Wait would otherwise also wait for a plugin that
	// outlives a killed harness and still holds the pipe.
	out, err := os.Create(run.output)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	alive := filepath.Join(tmp, "alive")
	run.cmd = exec.Command(bin)
	run.cmd.Env = append(os.Environ(), runLockProcess+"="+mode, runLockConfig+"="+cfg, runLockTarget+"="+target, runLockDir+"="+dir,
		runLockAlive+"="+alive,
		shared.GetHandshakeConfig().MagicCookieKey+"=", "GORACE=atexit_sleep_ms=0")
	run.cmd.Stdout, run.cmd.Stderr = out, out
	if err := run.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		run.finish()
		_ = run.cmd.Process.Kill()
		// The plugin of a killed harness can still be writing to the directories
		// the test is about to remove.
		ctx, cancel := context.WithTimeout(context.Background(), runLockTimeout)
		defer cancel()
		lock := flock.New(alive)
		if _, err := lock.TryLockContext(ctx, 10*time.Millisecond); err != nil {
			t.Errorf("waiting for the plugin to end: %v", err)
		}
		_ = lock.Close()
	})
	return run
}

func (r *overlappingRun) finish() { _ = os.WriteFile(r.release, nil, 0o600) }

func (r *overlappingRun) text() string {
	data, _ := os.ReadFile(r.output)
	return string(data)
}

func (r *overlappingRun) waiting() bool {
	return strings.Contains(r.text(), "Waiting for another run")
}

func (r *overlappingRun) requireExit(t *testing.T, want int) {
	t.Helper()
	timer := time.AfterFunc(runLockTimeout, func() { _ = r.cmd.Process.Kill() })
	defer timer.Stop()
	err := r.cmd.Wait()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatal(err)
	}
	if got := r.cmd.ProcessState.ExitCode(); got != want {
		t.Errorf("run exit = %d, want %d:\n%s", got, want, r.text())
	}
}

func (r *overlappingRun) requireUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(runLockTimeout); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never happened:\n%s", what, r.text())
		}
	}
}

func (r *overlappingRun) requireStarted(t *testing.T) {
	t.Helper()
	r.requireUntil(t, "the plugin starting", func() bool { return runLockFileExists(r.started) })
}

// requireInFile fails unless the file dir/name/name+ext says message.
func requireInFile(t *testing.T, dir, name, ext, message string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name, name+ext))
	if err != nil || !strings.Contains(string(data), message) {
		t.Errorf("%s does not say %q (%v):\n%s", name+ext, message, err, data)
	}
}

// requireLaterFailure checks that the results and the log both come from the
// run started last, which failed.
func requireLaterFailure(t *testing.T, dir, name string) {
	t.Helper()
	requireInFile(t, dir, name, ".yaml", laterFailure)
	requireInFile(t, dir, name, ".log", laterFailure)
}

const laterFailure = "the later check failed"

// The run started last is the one left on disk, even when it would have ended
// first. Results go in a directory named after utils.SafeFileName of the
// target, so owner/repo and owner_repo share one.
func TestRunOverlap_LaterFailureIsKept(t *testing.T) {
	for _, tc := range []struct{ name, first, second, dir string }{
		{"one target", "svc", "svc", "svc"},
		{"targets that share a directory", "owner/repo", "owner_repo", "owner_repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			first := startOverlappingRun(t, dir, tc.first, true, "")
			first.requireStarted(t)
			second := startOverlappingRun(t, dir, tc.second, false, laterFailure)
			second.requireUntil(t, "the second run waiting", second.waiting)
			if runLockFileExists(second.started) {
				t.Error("the second run started its plugin while the first was still going")
			}
			first.finish()
			first.requireExit(t, TestPass)
			second.requireExit(t, TestFail)
			requireLaterFailure(t, dir, tc.dir)
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Errorf("want only %s in the write directory, got %v (%v)", tc.dir, entries, err)
			}
		})
	}
}

// A benchmark's plugin writes the log and results too, so a run and a benchmark
// of one target wait for each other.
func TestRunOverlap_Benchmark(t *testing.T) {
	for _, tc := range []struct {
		first, second string
		exit          int // of the second, whose check fails
	}{
		{overlapRun, overlapBenchmark, TestPass}, // a benchmark of a failing plugin is valid
		{overlapBenchmark, overlapRun, TestFail},
	} {
		t.Run(tc.second+" after "+tc.first, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			first := startOverlapping(t, tc.first, dir, "owner/repo", true, "")
			first.requireStarted(t)
			second := startOverlapping(t, tc.second, dir, "owner/repo", false, laterFailure)
			second.requireUntil(t, "the second one waiting", second.waiting)
			if runLockFileExists(second.started) {
				t.Error("the second one started its plugin while the first was still going")
			}
			first.finish()
			first.requireExit(t, TestPass)
			second.requireExit(t, tc.exit)
			requireLaterFailure(t, dir, "owner_repo")
		})
	}
}

func TestRunOverlap_AnotherTargetDoesNotWait(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first := startOverlappingRun(t, dir, "svc", true, "")
	first.requireStarted(t)
	other := startOverlappingRun(t, dir, "other", false, "")
	other.requireExit(t, TestPass)
	if other.waiting() {
		t.Error("a run of another target waited")
	}
	first.finish()
	first.requireExit(t, TestPass)
}

func TestRunOverlap_KilledRunDoesNotBlock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	first := startOverlappingRun(t, dir, "svc", true, "")
	first.requireStarted(t)
	if err := first.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = first.cmd.Wait()
	next := startOverlappingRun(t, dir, "svc", false, laterFailure)
	next.requireExit(t, TestFail)
}

// An interrupted run keeps its outputs until its plugin has stopped, so the
// plugin cannot write over the results of the run that was waiting.
func TestRunOverlap_InterruptedRunHoldsUntilItsPluginStops(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send an interrupt to another process")
	}
	t.Parallel()
	dir := t.TempDir()
	first := startOverlappingRun(t, dir, "svc", true, "")
	first.requireStarted(t)
	second := startOverlappingRun(t, dir, "svc", false, laterFailure)
	second.requireUntil(t, "the second run waiting", second.waiting)
	if err := first.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	first.requireUntil(t, "the interrupt", func() bool { return strings.Contains(first.text(), "asked svc to stop") })
	time.Sleep(4 * runLockRetry)
	if runLockFileExists(second.started) {
		t.Error("the second run started while the interrupted run's plugin was still going")
	}
	first.finish()
	first.requireExit(t, Aborted)
	second.requireExit(t, TestFail)
	requireLaterFailure(t, dir, "svc")
}

func TestRunOverlap_InterruptEndsTheWait(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send an interrupt to another process")
	}
	t.Parallel()
	dir := t.TempDir()
	first := startOverlappingRun(t, dir, "svc", true, "")
	first.requireStarted(t)
	second := startOverlappingRun(t, dir, "svc", false, laterFailure)
	second.requireUntil(t, "the second run waiting", second.waiting)
	if err := second.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	second.requireExit(t, Aborted)
	if runLockFileExists(second.started) {
		t.Error("the interrupted run started its plugin")
	}
	if !strings.Contains(second.text(), "no plugin was started") {
		t.Errorf("the run does not say why nothing ran:\n%s", second.text())
	}
	first.finish()
	first.requireExit(t, TestPass)
	requireInFile(t, dir, "svc", ".yaml", "the earlier check passed")
}
