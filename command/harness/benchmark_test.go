package harness

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// benchBufWriter is a minimal command.Writer capturing output for assertions.
type benchBufWriter struct{ bytes.Buffer }

func (b *benchBufWriter) Flush() error { return nil }

type benchErrorWriter struct {
	writeErr error
	flushErr error
}

func (w *benchErrorWriter) Write(p []byte) (int, error) {
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	return len(p), nil
}

func (w *benchErrorWriter) Flush() error { return w.flushErr }

func TestBenchmarkOutputErrors(t *testing.T) {
	report := &pluginkit.BenchmarkReport{PluginName: "demo", ServiceName: "test"}
	writeErr := errors.New("write failed")
	flushErr := errors.New("flush failed")

	t.Run("text write", func(t *testing.T) {
		w := &benchErrorWriter{writeErr: writeErr}
		err := writeBenchmarkOutput(&cobra.Command{}, func() Writer { return w }, report, TestPass, t.TempDir(), false)
		if !errors.Is(err, writeErr) {
			t.Errorf("expected write error, got %v", err)
		}
	})

	t.Run("text flush", func(t *testing.T) {
		w := &benchErrorWriter{flushErr: flushErr}
		err := writeBenchmarkOutput(&cobra.Command{}, func() Writer { return w }, report, TestPass, t.TempDir(), false)
		if !errors.Is(err, flushErr) {
			t.Errorf("expected flush error, got %v", err)
		}
	})

	t.Run("text write and flush", func(t *testing.T) {
		w := &benchErrorWriter{writeErr: writeErr, flushErr: flushErr}
		err := writeBenchmarkOutput(&cobra.Command{}, func() Writer { return w }, report, TestPass, t.TempDir(), false)
		if !errors.Is(err, writeErr) || !errors.Is(err, flushErr) {
			t.Errorf("expected both output errors, got %v", err)
		}
	})

	t.Run("json write", func(t *testing.T) {
		cmd := &cobra.Command{}
		cmd.SetOut(&benchErrorWriter{writeErr: writeErr})
		err := writeBenchmarkOutput(cmd, func() Writer { t.Fatal("unexpected text writer request"); return nil }, report, TestPass, t.TempDir(), true)
		if !errors.Is(err, writeErr) {
			t.Errorf("expected JSON write error, got %v", err)
		}
	})
}

func TestGetBenchmarkCmd_Shape(t *testing.T) {
	cmd := GetBenchmarkCmd(func() Writer { return &benchBufWriter{} })
	if cmd.Use != "benchmark <plugin-binary>" {
		t.Errorf("unexpected Use: %q", cmd.Use)
	}
	for _, flag := range []string{"service", "target", "json", "write-directory", "payload-only"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("expected --%s flag", flag)
		}
	}
}

func TestBenchmarkCmd_RequiresTarget(t *testing.T) {
	cmd := GetBenchmarkCmd(func() Writer { return &benchBufWriter{} })
	cmd.SetArgs([]string{"/does/not/matter"})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "--target is required") {
		t.Errorf("expected missing-target error, got: %v", err)
	}
}

// --target and its legacy alias --service both satisfy the requirement; when
// both are given, --target wins. A bogus binary path keeps Execute from
// launching a plugin while still proving flag resolution ran past validation.
func TestBenchmarkCmd_TargetAliasAccepted(t *testing.T) {
	for _, args := range [][]string{
		{"/does/not/exist", "--target", "tgt1"},
		{"/does/not/exist", "-s", "svc1"},
		{"/does/not/exist", "--target", "tgt1", "-s", "svc1"},
	} {
		cmd := GetBenchmarkCmd(func() Writer { return &benchBufWriter{} })
		cmd.SetArgs(args)
		cmd.SilenceUsage = true
		cmd.SilenceErrors = true
		err := cmd.Execute()
		if err == nil || strings.Contains(err.Error(), "is required") {
			t.Errorf("args %v: expected binary-path error, got: %v", args, err)
		}
	}
}

func TestResolvePluginBinary(t *testing.T) {
	tmpDir := t.TempDir()

	t.Run("missing file", func(t *testing.T) {
		if _, err := resolvePluginBinary(filepath.Join(tmpDir, "nope")); err == nil {
			t.Error("expected error for missing binary")
		}
	})

	t.Run("directory", func(t *testing.T) {
		if _, err := resolvePluginBinary(tmpDir); err == nil {
			t.Error("expected error for directory")
		}
	})

	t.Run("plugin source directory points at the build step", func(t *testing.T) {
		srcDir := filepath.Join(tmpDir, "src")
		if err := os.Mkdir(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, err := resolvePluginBinary(srcDir)
		if err == nil || !strings.Contains(err.Error(), "source directory") {
			t.Errorf("expected a source-directory diagnosis, got: %v", err)
		}
	})

	t.Run("not executable", func(t *testing.T) {
		p := filepath.Join(tmpDir, "plain")
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := resolvePluginBinary(p); err == nil {
			t.Error("expected error for non-executable file")
		}
	})

	t.Run("executable resolves to absolute", func(t *testing.T) {
		p := filepath.Join(tmpDir, "bin")
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		resolved, err := resolvePluginBinary(p)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !filepath.IsAbs(resolved) {
			t.Errorf("expected absolute path, got %q", resolved)
		}
	})
}

func TestParseBenchmarkReport(t *testing.T) {
	readErr := os.ErrNotExist
	startErr := errors.New("loader exploded")

	t.Run("plugin failure explains a missing report", func(t *testing.T) {
		_, err := parseBenchmarkReport(nil, readErr, startErr, "/x/benchmark.json")
		if err == nil || !strings.Contains(err.Error(), "failed before producing a benchmark report") {
			t.Errorf("expected the plugin failure to be surfaced, got: %v", err)
		}
		if !errors.Is(err, startErr) {
			t.Errorf("expected the plugin's error to be wrapped, got: %v", err)
		}
	})

	t.Run("missing report after a clean run points at an old SDK", func(t *testing.T) {
		_, err := parseBenchmarkReport(nil, readErr, nil, "/x/benchmark.json")
		// assert on the remedy, not just the diagnosis — the actionable half is
		// the part users need and the part easiest to lose in a reword
		if err == nil || !strings.Contains(err.Error(), "benchmark instrumentation") ||
			!strings.Contains(err.Error(), "rebuilding it against a newer privateer-sdk") {
			t.Errorf("expected the old-SDK diagnosis and its remedy, got: %v", err)
		}
	})

	t.Run("malformed report", func(t *testing.T) {
		_, err := parseBenchmarkReport([]byte("{not json"), nil, nil, "/x/benchmark.json")
		if err == nil || !strings.Contains(err.Error(), "parsing benchmark report") {
			t.Errorf("expected a parse error, got: %v", err)
		}
	})

	t.Run("valid report", func(t *testing.T) {
		report, err := parseBenchmarkReport([]byte(`{"plugin-name":"p","total-duration-ns":5}`), nil, nil, "/x/benchmark.json")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if report.PluginName != "p" || report.TotalDurationNs != 5 {
			t.Errorf("report not parsed: %+v", report)
		}
	})
}

func TestRenderBenchmark(t *testing.T) {
	calls := 22
	report := &pluginkit.BenchmarkReport{
		Schema:        pluginkit.BenchmarkSchema,
		PluginName:    "github-repo",
		PluginVersion: "v1.0.0",
		ServiceName:   "myrepo",
		Loaders: []pluginkit.LoaderTiming{
			{Scope: "orchestrator", Func: "github.com/ossf/pvtr-github-repo/data.Loader", DurationNs: 9_000_000_000},
		},
		Suites: []pluginkit.SuiteTiming{
			{
				CatalogId:  "osps-baseline",
				DurationNs: 1_500_000_000,
				Steps: []pluginkit.StepTiming{
					{ControlId: "OSPS-AC-01", RequirementId: "OSPS-AC-01.01", StepIndex: 0, Step: "github.com/ossf/pvtr-github-repo/eval.SlowStep", Result: "Passed", DurationNs: 1_200_000_000},
					{ControlId: "OSPS-AC-02", RequirementId: "OSPS-AC-02.01", StepIndex: 0, Step: "github.com/ossf/pvtr-github-repo/eval.FastStep", Result: "Failed", DurationNs: 5_000_000},
				},
			},
		},
		TotalDurationNs: 11_000_000_000,
		APICalls:        &calls,
		WallClockNs:     11_400_000_000,
	}

	w := &benchBufWriter{}
	if err := renderBenchmark(w, report, 0, "/tmp/out"); err != nil {
		t.Fatalf("render benchmark: %v", err)
	}
	out := w.String()

	for _, want := range []string{
		"github-repo (v1.0.0) service=myrepo",
		"payload retrieval (orchestrator)",
		"data.Loader",
		"OSPS-AC-01.01",
		"eval.SlowStep",
		"unattributed",
		"API calls reported by payload: 22",
		"81.8%", // loader share of 11s total
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected output to contain %q\n---\n%s", want, out)
		}
	}

	// Sorted by cost: the loader line must come before the slow step, which
	// must come before the fast step.
	loaderIdx := strings.Index(out, "payload retrieval")
	slowIdx := strings.Index(out, "eval.SlowStep")
	fastIdx := strings.Index(out, "eval.FastStep")
	if loaderIdx >= slowIdx || slowIdx >= fastIdx {
		t.Errorf("expected rows sorted by cost (loader < slow < fast), got positions %d, %d, %d\n---\n%s", loaderIdx, slowIdx, fastIdx, out)
	}
}

// A reused --write-directory must not let a previous run's report be presented
// as the current run's result.
func TestRunBenchmark_ClearsStaleReport(t *testing.T) {
	writeDir := t.TempDir()
	service := "test-service"

	reportPath := filepath.Join(writeDir, service, pluginkit.BenchmarkFileName)
	if err := os.MkdirAll(filepath.Dir(reportPath), 0o755); err != nil {
		t.Fatalf("seeding report dir: %v", err)
	}
	stale := []byte(`{"schema":"privateer-benchmark/v1","plugin-name":"stale-run"}`)
	if err := os.WriteFile(reportPath, stale, 0o640); err != nil {
		t.Fatalf("seeding stale report: %v", err)
	}

	// The binary does not exist, so this run produces no report of its own.
	report, _, err := runBenchmark(context.Background(), filepath.Join(writeDir, "no-such-plugin"), service, writeDir, false, 0, os.Stdout)
	if err == nil {
		t.Fatalf("expected an error for a failed run, got report %+v", report)
	}
	if report != nil {
		t.Errorf("expected no report from a failed run, got %+v", report)
	}
	if _, statErr := os.Stat(reportPath); !os.IsNotExist(statErr) {
		data, _ := os.ReadFile(reportPath)
		t.Errorf("stale report survived the run: %s", data)
	}
}

// Which plugin outcomes invalidate a benchmark: a run that broke does, a run
// whose controls merely failed does not.
func TestBenchmarkRunError(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitCode int
		wantErr  bool
	}{
		{"passing run", TestPass, false},
		{"failed controls are still worth benchmarking", TestFail, false},
		{"no tests", NoTests, false},
		{"aborted", Aborted, false},
		{"internal error invalidates the numbers", InternalError, true},
		{"bad usage invalidates the numbers", BadUsage, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := benchmarkRunError(tc.exitCode)
			if tc.wantErr && err == nil {
				t.Errorf("expected exit code %d to fail the benchmark", tc.exitCode)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("expected exit code %d to succeed, got: %v", tc.exitCode, err)
			}
			if tc.wantErr && ExitCode(err) != tc.exitCode {
				t.Errorf("pvtr would exit %d, want the plugin's %d", ExitCode(err), tc.exitCode)
			}
		})
	}
}

// The benchmark judges a plugin's Start result the way pvtr run does: an
// unknown code, or TestPass with an error, fails the benchmark even when the
// plugin wrote a report.
func TestSettleBenchmarkStart(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name     string
		code     int
		err      error
		wantCode int
		wantLog  string
	}{
		{"passing run", TestPass, nil, TestPass, ""},
		{"failed controls", TestFail, nil, TestFail, ""},
		{"unknown code", 42, nil, InternalError, "unknown exit code 42"},
		{"pass with error", TestPass, boom, InternalError, "plugin run returned an error: boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := hclog.New(&hclog.LoggerOptions{Output: &buf, Level: hclog.Error})
			got := settleBenchmarkStart(logger, tc.code, tc.err)
			if got != tc.wantCode {
				t.Errorf("code = %d, want %d", got, tc.wantCode)
			}
			if failed := benchmarkRunError(got) != nil; failed != (tc.wantCode == InternalError) {
				t.Errorf("benchmarkRunError(%d) failed = %v", got, failed)
			}
			if tc.wantLog == "" && buf.Len() > 0 {
				t.Errorf("unexpected log: %s", buf.String())
			}
			if !strings.Contains(buf.String(), tc.wantLog) {
				t.Errorf("log %q does not contain %q", buf.String(), tc.wantLog)
			}
		})
	}
}

// With require-signed-plugins on, benchmark refuses a binary that is not
// installed in plugins.json before it ever execs it.
func TestBenchmarkCmd_RequireSignedRefusesUninstalledBinary(t *testing.T) {
	dir := t.TempDir()
	viper.Set("binaries-path", dir)
	viper.Set("require-signed-plugins", true)
	t.Cleanup(viper.Reset)

	marker := filepath.Join(dir, "ran")
	bin := filepath.Join(t.TempDir(), "fresh-build")
	script := "#!/bin/sh\ntouch " + marker + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := GetBenchmarkCmd(func() Writer { return &benchBufWriter{} })
	cmd.SetArgs([]string{bin, "--target", "tgt1"})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err := cmd.Execute()
	if !errors.Is(err, command.ErrPluginVerification) {
		t.Fatalf("expected verification refusal, got: %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("benchmark executed the binary despite the refusal")
	}
}

// A config that failed to load leaves require-signed-plugins reading false, so
// benchmark must refuse it instead of exec'ing a binary the policy would block.
func TestBenchmarkCmd_RefusesAConfigThatDidNotLoad(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	t.Cleanup(func() { configload.Record(nil) })
	viper.Set("binaries-path", t.TempDir())
	loadErr := errors.New("parse error")
	configload.Record(loadErr)

	marker := filepath.Join(t.TempDir(), "ran")
	bin := filepath.Join(t.TempDir(), "fresh-build")
	script := "#!/bin/sh\ntouch " + marker + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := GetBenchmarkCmd(func() Writer { return &benchBufWriter{} })
	cmd.SetArgs([]string{bin, "--target", "tgt1"})
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err := cmd.Execute()
	if !errors.Is(err, loadErr) {
		t.Fatalf("expected the config load error, got: %v", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Error("benchmark executed the binary despite the unreadable config")
	}
}

func TestBenchmarkPluginCmd_LogLevelForwarding(t *testing.T) {
	t.Run("omits --loglevel arg and env override when not explicitly set", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(func() {
			viper.Reset()
			configload.BindBaseFlags(nil)
		})
		t.Setenv("PVTR_LOGLEVEL", "")
		root := &cobra.Command{Use: "pvtr"}
		command.SetBase(root)
		if err := root.PersistentFlags().Parse(nil); err != nil {
			t.Fatal(err)
		}
		cmd := benchmarkPluginCmd("/bin/true", "svc", "/tmp/out", false)
		for _, a := range cmd.Args {
			if strings.HasPrefix(a, "--loglevel=") {
				t.Errorf("expected no --loglevel arg, got %q", a)
			}
		}
		if slices.Contains(cmd.Env, "PVTR_LOGLEVEL=error") {
			t.Errorf("expected no default PVTR_LOGLEVEL override in env %v", cmd.Env)
		}
	})

	t.Run("forwards trimmed explicit --loglevel via PVTR_LOGLEVEL", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(func() {
			viper.Reset()
			configload.BindBaseFlags(nil)
		})
		t.Setenv("PVTR_LOGLEVEL", "trace")
		root := &cobra.Command{Use: "pvtr"}
		command.SetBase(root)
		if err := root.PersistentFlags().Parse([]string{"--loglevel", " debug "}); err != nil {
			t.Fatal(err)
		}
		cmd := benchmarkPluginCmd("/bin/true", "svc", "/tmp/out", false)
		for _, a := range cmd.Args {
			if strings.HasPrefix(a, "--loglevel=") {
				t.Errorf("expected no --loglevel CLI arg, got %q", a)
			}
		}
		var got string
		for _, kv := range cmd.Env {
			if val, ok := strings.CutPrefix(kv, "PVTR_LOGLEVEL="); ok {
				got = val
			}
		}
		if got != "debug" {
			t.Errorf("expected last PVTR_LOGLEVEL=debug in env, got %q", got)
		}
	})

	t.Run("benchmark client skips host env re-append", func(t *testing.T) {
		cmd := benchmarkPluginCmd("/bin/true", "svc", "/tmp/out", false)
		cfg := benchmarkClientConfig(cmd, hclog.NewNullLogger(), os.Stdout)
		if !cfg.SkipHostEnv {
			t.Error("expected SkipHostEnv=true so go-plugin does not re-append os.Environ() over PVTR_* overrides")
		}
	})

	t.Run("benchmark client can be stopped with CleanupClients", func(t *testing.T) {
		cmd := benchmarkPluginCmd("/bin/true", "svc", "/tmp/out", false)
		cfg := benchmarkClientConfig(cmd, hclog.NewNullLogger(), os.Stdout)
		if !cfg.Managed {
			t.Error("expected Managed=true so an interrupted harness can kill the plugin with hcplugin.CleanupClients")
		}
	})
}
