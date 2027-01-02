package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

// The benchmark tests run this test binary as the plugin: with
// benchPluginEnv set, TestMain serves a plugin instead of running tests.
const (
	benchPluginEnv = "SDK_TEST_BENCH_PLUGIN"
	// benchPIDEnv names a file the plugin writes its PID to when it starts.
	benchPIDEnv = "SDK_TEST_BENCH_PID"
	// benchReportEnv names where the "report" plugin writes its report.
	benchReportEnv = "SDK_TEST_BENCH_REPORT"
)

// serveBenchPlugin serves benchPlugin in mode, and returns the exit code.
func serveBenchPlugin(mode string) int {
	if path := os.Getenv(benchPIDEnv); path != "" {
		if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return shared.InternalError
		}
	}
	shared.Serve("bench-plugin", &shared.ServeOpts{Plugin: benchPlugin{mode: mode}})
	return shared.TestPass
}

// benchPlugin is the plugin the benchmark tests run. "hang" never returns
// from Start on its own; "report" writes a benchmark report, as a plugin
// built with the SDK does, and returns TestPass.
type benchPlugin struct{ mode string }

func (p benchPlugin) Start() (int, error) {
	switch p.mode {
	case "hang":
		time.Sleep(10 * time.Minute)
		return shared.TestPass, nil
	case "report":
		path := os.Getenv(benchReportEnv)
		data, _ := json.Marshal(pluginkit.BenchmarkReport{Schema: pluginkit.BenchmarkSchema, PluginName: "bench-plugin", PluginVersion: "1.0.0"})
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return shared.InternalError, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return shared.InternalError, err
		}
		return shared.TestPass, nil
	}
	return shared.BadUsage, fmt.Errorf("unknown mode %q", p.mode)
}

// benchProcess sets up a run of this test binary as a plugin in mode, and
// returns the write directory and the file its PID lands in.
func benchProcess(t *testing.T, mode, service string) (writeDir, pidFile string) {
	t.Helper()
	writeDir = t.TempDir()
	pidFile = filepath.Join(t.TempDir(), "pid")
	t.Setenv(benchPluginEnv, mode)
	t.Setenv(benchPIDEnv, pidFile)
	t.Setenv(benchReportEnv, filepath.Join(writeDir, service, pluginkit.BenchmarkFileName))
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("loglevel", "off")
	return writeDir, pidFile
}

// selfBinary is this test binary, which serves as the plugin.
func selfBinary(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

func TestRunBenchmark_Timeout(t *testing.T) {
	writeDir, pidFile := benchProcess(t, "hang", "svc")
	start := time.Now()
	report, code, err := runBenchmark(t.Context(), selfBinary(t), "svc", writeDir, false, time.Second, io.Discard)
	took := time.Since(start)
	if report != nil || code != shared.InternalError {
		t.Fatalf("report = %+v, code = %d; want no report and InternalError", report, code)
	}
	if err == nil || !strings.Contains(err.Error(), "plugin did not finish within 1s, so pvtr stopped it") ||
		!strings.Contains(err.Error(), "it wrote no benchmark report") {
		t.Errorf("err = %v", err)
	}
	if took > 15*time.Second {
		t.Errorf("benchmark took %s with a 1s timeout", took)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the plugin never started: %v", err)
	}
	pid, _ := strconv.Atoi(string(data))
	waitForExit(t, pid)
}

func TestRunBenchmark_WithinTimeout(t *testing.T) {
	for name, timeout := range map[string]time.Duration{"a timeout": 30 * time.Second, "no limit": 0} {
		t.Run(name, func(t *testing.T) {
			writeDir, _ := benchProcess(t, "report", "svc")
			report, code, err := runBenchmark(t.Context(), selfBinary(t), "svc", writeDir, false, timeout, io.Discard)
			if err != nil || code != shared.TestPass {
				t.Fatalf("code = %d, err = %v", code, err)
			}
			if report == nil || report.PluginName != "bench-plugin" || report.WallClockNs <= 0 {
				t.Errorf("report = %+v", report)
			}
		})
	}
}

// pvtr benchmark --timeout stops a plugin that runs past it, and the command
// fails with the reason.
func TestBenchmarkCmd_Timeout(t *testing.T) {
	writeDir, _ := benchProcess(t, "hang", "svc")
	var out benchBufWriter
	cmd := benchmarkCmd(func() Writer { return &out })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{selfBinary(t), "--target", "svc", "--write-directory", writeDir, "--timeout", "1s"})
	start := time.Now()
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "did not finish within 1s") {
		t.Fatalf("err = %v, want the timeout", err)
	}
	if code := ExitCode(err); code != shared.InternalError {
		t.Errorf("pvtr would exit %d, want InternalError", code)
	}
	if took := time.Since(start); took > 15*time.Second {
		t.Errorf("took %s", took)
	}
}

// With no --timeout, benchmark uses the target's timeout from the config.
func TestBenchmarkCmd_TimeoutFromConfig(t *testing.T) {
	writeDir, _ := benchProcess(t, "hang", "svc")
	viper.Set("targets.svc.timeout", "1s")
	var out benchBufWriter
	cmd := benchmarkCmd(func() Writer { return &out })
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{selfBinary(t), "--target", "svc", "--write-directory", writeDir})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "did not finish within 1s") {
		t.Fatalf("err = %v, want the config's timeout", err)
	}
}

func TestBenchmarkTimeout(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("timeout", "10m")
	viper.Set("targets.svc.timeout", "2m")
	viper.Set("targets.bad.timeout", "soon")
	for _, tc := range []struct {
		name, flag string
		set        bool
		service    string
		want       time.Duration
		err        string
	}{
		{name: "the target's timeout", service: "svc", want: 2 * time.Minute},
		{name: "the top-level timeout", service: "other", want: 10 * time.Minute},
		{name: "the flag over the config", flag: "5s", set: true, service: "svc", want: 5 * time.Second},
		{name: "the flag at 0 lifts the limit", flag: "0", set: true, service: "svc"},
		{name: "the flag empty lifts the limit", flag: "", set: true, service: "svc"},
		{name: "a bad flag", flag: "5", set: true, service: "svc", err: `--timeout "5" is not a duration`},
		{name: "a negative flag", flag: "-5s", set: true, service: "svc", err: `--timeout "-5s" must not be negative`},
		{name: "a bad config", service: "bad", err: "bad timeout for target bad: targets.bad.timeout is \"soon\""},
		{name: "the flag hides a bad config", flag: "1m", set: true, service: "bad", want: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := benchmarkTimeout(tc.flag, tc.set, tc.service)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Errorf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

// A bad timeout fails the benchmark with BadUsage, as pvtr run does, before
// the plugin starts.
func TestBenchmarkCmd_BadTimeoutStartsNothing(t *testing.T) {
	for _, tc := range []struct {
		name, flag, config, err string
	}{
		{name: "the flag", flag: "forever", err: `--timeout "forever" is not a duration`},
		{name: "the config", config: "soon", err: `bad timeout for target svc`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeDir, pidFile := benchProcess(t, "report", "svc")
			args := []string{selfBinary(t), "--target", "svc", "--write-directory", writeDir}
			if tc.flag != "" {
				args = append(args, "--timeout", tc.flag)
			}
			if tc.config != "" {
				viper.Set("targets.svc.timeout", tc.config)
			}
			var out benchBufWriter
			cmd := benchmarkCmd(func() Writer { return &out })
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs(args)
			err := cmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("err = %v", err)
			}
			if code := ExitCode(err); code != shared.BadUsage {
				t.Errorf("pvtr would exit %d, want BadUsage", code)
			}
			if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
				t.Errorf("the plugin started despite a bad timeout")
			}
		})
	}
}

// harness.Run, the entry point pvtr run calls, applies the target's timeout.
func TestRun_TimeoutThroughHarness(t *testing.T) {
	_, pidFile := benchProcess(t, "hang", "svc")
	viper.Set("targets.svc.timeout", "1s")
	viper.Set("targets.svc.plugin", "test/bench")
	self := selfBinary(t)
	cmd := exec.Command(self)
	cmd.Env = os.Environ()
	pkg := &PluginPkg{Name: "test/bench", Path: self, ServiceTarget: "svc", Installed: true, Requested: true, Command: cmd}

	var out benchBufWriter
	var log strings.Builder
	logger := hclog.New(&hclog.LoggerOptions{Output: &log, Level: hclog.Error})
	start := time.Now()
	code := Run(context.Background(), &out, logger, func() []*PluginPkg { return []*PluginPkg{pkg} })
	if code != shared.InternalError || time.Since(start) > 15*time.Second {
		t.Fatalf("exit = %d after %s; log:\n%s", code, time.Since(start), log.String())
	}
	if pkg.Timeout != time.Second || !strings.Contains(log.String(), "plugin for svc did not finish within 1s") {
		t.Errorf("Timeout = %s; log:\n%s", pkg.Timeout, log.String())
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the plugin never started: %v", err)
	}
	pid, _ := strconv.Atoi(string(data))
	waitForExit(t, pid)
}
