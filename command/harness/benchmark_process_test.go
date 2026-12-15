package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(benchmarkProcessMode); mode != "" {
		handshake := shared.GetHandshakeConfig()
		if os.Getenv(handshake.MagicCookieKey) == handshake.MagicCookieValue {
			shared.Serve(benchmarkPlugin, &shared.ServeOpts{Plugin: benchmarkStreamPlugin{}})
			return
		}
		cmd := GetBenchmarkCmd(func() Writer { return benchmarkProcessWriter{os.Stdout} })
		args := []string{os.Args[0], "--target", benchmarkTarget, "--write-directory", os.Getenv(benchmarkProcessDir)}
		if mode == "json" {
			args = append(args, "--json")
		}
		cmd.SetArgs(args)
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
