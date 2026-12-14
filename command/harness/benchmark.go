package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	hclog "github.com/hashicorp/go-hclog"
	hcplugin "github.com/hashicorp/go-plugin"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

type benchmarkRow struct {
	label      string
	detail     string
	durationNs int64
}

// benchmarkCmd returns the `pvtr benchmark` command. It takes the plugin binary
// path directly (not a manifest coordinate, so a freshly-built plugin needs no
// install), runs it once in benchmark mode, and renders the report the plugin
// writes. An older SDK without instrumentation produces no report.
func benchmarkCmd(writerFn func() Writer) *cobra.Command {
	var (
		service     string
		target      string
		jsonOut     bool
		writeDir    string
		payloadOnly bool
		timeout     string
	)

	benchmarkCmd := &cobra.Command{
		Use:   "benchmark <plugin-binary>",
		Short: "Time a plugin's payload retrieval and every step, and print a cost breakdown.",
		Long: "Run a plugin once with benchmark instrumentation enabled and print a breakdown " +
			"of where the time went: payload retrieval (the loader) separately from each " +
			"individual assessment step, using monotonic sub-millisecond durations.\n\n" +
			"Takes the path to a compiled plugin binary — the plugin runs as a separate " +
			"process, so build it first (`make build`, or `go build -o <name> .`) and pass " +
			"the resulting executable. The named --target (or its legacy alias --service) " +
			"must exist in the config file so the plugin has its vars, catalogs, and applicability.",
		Args: cobra.ExactArgs(1),
		// runtime failures shouldn't reprint usage text
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if target != "" {
				service = target
			}
			if service == "" {
				return fmt.Errorf("--target is required: the plugin needs a configured target to evaluate")
			}
			binPath, err := resolvePluginBinary(args[0])
			if err != nil {
				return err
			}
			limit, err := benchmarkTimeout(timeout, cmd.Flags().Changed("timeout"), service)
			if err != nil {
				return &ExitCodeError{Code: BadUsage, Err: err}
			}
			// Same gate as `pvtr run`: with require-signed-plugins on, only an
			// installed, verified binary may be benchmarked, and the installed
			// path that was hashed is the one exec'd.
			binPath, err = command.VerifyPluginBinaryPath(binPath)
			if err != nil {
				return err
			}
			if writeDir == "" {
				writeDir, err = os.MkdirTemp("", "pvtr-benchmark-")
				if err != nil {
					return fmt.Errorf("creating benchmark output directory: %w", err)
				}
			}

			report, exitCode, err := runBenchmark(binPath, service, writeDir, payloadOnly, limit)
			if err != nil {
				// Keep the code the run ended with, such as InternalError
				// for a plugin stopped at its timeout. A run that ended
				// TestPass still failed to benchmark, so it exits 1.
				if exitCode != TestPass {
					return &ExitCodeError{Code: exitCode, Err: err}
				}
				return err
			}

			if jsonOut {
				data, err := json.MarshalIndent(report, "", "  ")
				if err != nil {
					return fmt.Errorf("marshaling benchmark report: %w", err)
				}
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), string(data))
			} else {
				w := writerFn()
				renderBenchmark(w, report, exitCode, writeDir)
				_ = w.Flush()
			}
			// Reported after the breakdown, not instead of it: a broken run's
			// timings are still worth reading while diagnosing the breakage.
			return benchmarkRunError(exitCode)
		},
	}
	benchmarkCmd.Flags().StringVarP(&service, "service", "s", "", "Named service from the config to evaluate (alias for --target)")
	benchmarkCmd.Flags().StringVar(&target, "target", "", "Named target from the config to evaluate (required)")
	benchmarkCmd.Flags().BoolVar(&jsonOut, "json", false, "Emit the machine-readable benchmark report as JSON (for diffing runs in CI)")
	benchmarkCmd.Flags().StringVarP(&writeDir, "write-directory", "w", "", "Directory for the run's results and report (default: a temp directory)")
	benchmarkCmd.Flags().BoolVar(&payloadOnly, "payload-only", false, "Stop after payload retrieval and time only the loader (skip assessment steps)")
	benchmarkCmd.Flags().StringVar(&timeout, "timeout", "", "Stop the plugin if it runs longer than this Go duration, such as 30m; 0 means no limit (default: the target's timeout in the config)")
	return benchmarkCmd
}

// benchmarkTimeout returns how long the benchmarked plugin may run: the
// --timeout flag when it was passed, else the target's timeout from the
// config, as pvtr run reads it.
func benchmarkTimeout(flagValue string, flagSet bool, service string) (time.Duration, error) {
	if !flagSet {
		limit, err := config.GetServiceTimeout(service)
		if err != nil {
			return 0, fmt.Errorf("bad timeout for target %s: %w", service, err)
		}
		return limit, nil
	}
	text := strings.TrimSpace(flagValue)
	if text == "" {
		return 0, nil
	}
	limit, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("--timeout %q is not a duration such as \"30m\" or \"1h30m\"", flagValue)
	}
	if limit < 0 {
		return 0, fmt.Errorf("--timeout %q must not be negative (0 means no limit)", flagValue)
	}
	return limit, nil
}

// benchmarkRunError fails the benchmark when the plugin itself broke. Failed
// controls are a valid thing to benchmark, so TestFail stays a success here;
// only a plugin that could not complete invalidates the numbers.
func benchmarkRunError(exitCode int) error {
	switch exitCode {
	case InternalError, BadUsage:
		return &ExitCodeError{Code: exitCode, Err: fmt.Errorf("plugin exited %d — benchmark may be incomplete", exitCode)}
	}
	return nil
}

// settleBenchmarkStart returns the exit code to judge the benchmark by, the
// same way pvtr run judges a plugin: an unknown code, or TestPass with a start
// error, becomes InternalError, so benchmarkRunError fails the run. The start
// error is logged, because a report on disk would otherwise hide it.
func settleBenchmarkStart(logger hclog.Logger, code int, startErr error) int {
	if !shared.IsExitCode(code) {
		logger.Error(fmt.Sprintf("plugin returned unknown exit code %d, treating it as InternalError", code))
	}
	if startErr != nil {
		logger.Error(fmt.Sprintf("plugin run returned an error: %v", startErr))
	}
	return shared.NormalizeExitCode(code, startErr)
}

// resolvePluginBinary validates the path and returns it absolute, so exec never
// does a $PATH lookup for a bare name.
func resolvePluginBinary(arg string) (string, error) {
	binPath, err := filepath.Abs(arg)
	if err != nil {
		return "", fmt.Errorf("resolving plugin binary path %q: %w", arg, err)
	}
	info, err := os.Stat(binPath)
	if err != nil {
		return "", fmt.Errorf("plugin binary %q: %w", arg, err)
	}
	if info.IsDir() {
		// most likely mistake: pointing at the source tree instead of the binary
		if isPluginSource(binPath) {
			return "", fmt.Errorf(
				"%q is a plugin source directory, not a compiled binary — build it first (`make build`, or `go build -o <name> .`) and pass the resulting executable", arg)
		}
		return "", fmt.Errorf("plugin binary %q is a directory, not an executable", arg)
	}
	// Windows has no exec bit; let the exec attempt be the arbiter there.
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return "", fmt.Errorf("plugin binary %q is not executable", arg)
	}
	return binPath, nil
}

// isPluginSource reports whether dir looks like a Go plugin source tree, so the
// error can point at the build step.
func isPluginSource(dir string) bool {
	for _, marker := range []string{"go.mod", "main.go"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}

// runBenchmark executes the plugin once in benchmark mode and returns the
// report it wrote. Failed controls are not errors — benchmarking a failing run
// is valid — so the plugin's exit code is returned alongside the report.
func runBenchmark(binPath, service, writeDir string, payloadOnly bool, timeout time.Duration) (*pluginkit.BenchmarkReport, int, error) {
	reportPath := filepath.Join(writeDir, service, pluginkit.BenchmarkFileName)
	// A reused --write-directory may hold an earlier run's report; clear it so a
	// run that produces none says so instead of presenting the stale file as its own.
	if err := os.Remove(reportPath); err != nil && !os.IsNotExist(err) {
		return nil, InternalError, fmt.Errorf("clearing previous benchmark report %s: %w", reportPath, err)
	}

	pluginCmd := exec.Command(binPath,
		fmt.Sprintf("--config=%s", viper.GetString("config")),
		fmt.Sprintf("--loglevel=%s", viper.GetString("loglevel")),
		fmt.Sprintf("--service=%s", service),
		fmt.Sprintf("--write-directory=%s", writeDir),
	)
	// Deliberately env, not a flag: viper's AutomaticEnv maps these to the
	// benchmark / benchmark-payload-only config keys, so they follow normal
	// precedence without adding harness-only instrumentation to the flag set in
	// base.go — which every plugin would then advertise in its --help.
	pluginCmd.Env = append(os.Environ(), "PVTR_BENCHMARK=true")
	if payloadOnly {
		pluginCmd.Env = append(pluginCmd.Env, "PVTR_BENCHMARK_PAYLOAD_ONLY=true")
	}

	logger := hclog.New(&hclog.LoggerOptions{
		Name:   "benchmark",
		Level:  hclog.LevelFromString(viper.GetString("loglevel")),
		Output: os.Stderr,
	})
	client := hcplugin.NewClient(&hcplugin.ClientConfig{
		HandshakeConfig: shared.GetHandshakeConfig(),
		Plugins:         map[string]hcplugin.Plugin{shared.PluginName: &shared.Plugin{}},
		Cmd:             pluginCmd,
		Logger:          logger,
		SyncStdout:      os.Stdout,
		SyncStderr:      os.Stderr,
	})
	defer client.Kill()

	// brackets startup, handshake, and RPC — what the plugin-side total can't see
	wallStart := time.Now()
	rpcClient, err := client.Client()
	if err != nil {
		return nil, InternalError, fmt.Errorf("initializing plugin RPC client: %w", err)
	}
	rawPlugin, err := rpcClient.Dispense(shared.PluginName)
	if err != nil {
		return nil, InternalError, fmt.Errorf("dispensing plugin RPC client: %w", err)
	}
	plugin := rawPlugin.(shared.Pluginer)
	exitCode, startErr, timedOut := shared.StartWithin(plugin.Start, timeout, client.Kill)
	wallClock := time.Since(wallStart)
	if timedOut {
		return nil, exitCode, fmt.Errorf("plugin %w; it wrote no benchmark report", startErr)
	}
	exitCode = settleBenchmarkStart(logger, exitCode, startErr)

	data, readErr := os.ReadFile(reportPath)
	report, err := parseBenchmarkReport(data, readErr, startErr, reportPath)
	if err != nil {
		return nil, exitCode, err
	}
	report.WallClockNs = wallClock.Nanoseconds()
	return report, exitCode, nil
}

// parseBenchmarkReport returns the report or the best explanation of its absence.
func parseBenchmarkReport(data []byte, readErr, startErr error, reportPath string) (*pluginkit.BenchmarkReport, error) {
	if readErr != nil {
		if startErr != nil {
			return nil, fmt.Errorf("plugin run failed before producing a benchmark report: %w", startErr)
		}
		return nil, fmt.Errorf(
			"the run completed but no benchmark report was found at %s — the plugin may not have benchmark instrumentation; rebuilding it against a newer privateer-sdk will add it", reportPath)
	}
	report := &pluginkit.BenchmarkReport{}
	if err := json.Unmarshal(data, report); err != nil {
		return nil, fmt.Errorf("parsing benchmark report %s: %w", reportPath, err)
	}
	return report, nil
}

// renderBenchmark prints the breakdown: every segment sorted by cost, with a
// share-of-total column against the plugin-side total.
func renderBenchmark(w Writer, report *pluginkit.BenchmarkReport, exitCode int, writeDir string) {
	version := report.PluginVersion
	if version == "" {
		version = "unversioned"
	}
	_, _ = fmt.Fprintf(w, "Benchmark: %s (%s) service=%s\n", report.PluginName, version, report.ServiceName)
	_, _ = fmt.Fprintf(w, "Wall clock %v; plugin total %v; exit code %d; results in %s\n",
		formatNs(report.WallClockNs), formatNs(report.TotalDurationNs), exitCode, writeDir)
	if report.APICalls != nil {
		_, _ = fmt.Fprintf(w, "API calls reported by payload: %d\n", *report.APICalls)
	}
	_, _ = fmt.Fprintln(w)

	var rows []benchmarkRow
	var attributedNs int64
	for _, l := range report.Loaders {
		rows = append(rows, benchmarkRow{
			label:      "payload retrieval (" + l.Scope + ")",
			detail:     shortFuncName(l.Func),
			durationNs: l.DurationNs,
		})
		attributedNs += l.DurationNs
	}
	multiSuite := len(report.Suites) > 1
	for _, s := range report.Suites {
		// suite duration minus its steps is evaluation-loop overhead; give it its
		// own row so it isn't mislabeled as unattributed startup/writing cost
		var suiteStepsNs int64
		for _, st := range s.Steps {
			suiteStepsNs += st.DurationNs
		}
		if overhead := s.DurationNs - suiteStepsNs; overhead > 0 {
			rows = append(rows, benchmarkRow{
				label:      "evaluation overhead (" + s.CatalogId + ")",
				detail:     "applicability, aggregation, logging",
				durationNs: overhead,
			})
			attributedNs += overhead
		}
		for _, st := range s.Steps {
			label := st.RequirementId
			if multiSuite {
				label = s.CatalogId + " " + label
			}
			if st.StepIndex > 0 {
				label = fmt.Sprintf("%s step[%d]", label, st.StepIndex)
			}
			rows = append(rows, benchmarkRow{
				label:      label,
				detail:     shortFuncName(st.Step),
				durationNs: st.DurationNs,
			})
			attributedNs += st.DurationNs
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].durationNs > rows[j].durationNs })
	if unattributed := report.TotalDurationNs - attributedNs; unattributed > 0 {
		rows = append(rows, benchmarkRow{
			label:      "unattributed",
			detail:     "config, catalog parsing, result writing",
			durationNs: unattributed,
		})
	}

	_, _ = fmt.Fprintln(w, "SEGMENT\tFUNCTION\tDURATION\tSHARE")
	for _, row := range rows {
		_, _ = fmt.Fprintf(w, "%s\t%s\t%v\t%s\n", row.label, row.detail, formatNs(row.durationNs), share(row.durationNs, report.TotalDurationNs))
	}
}

// formatNs renders a duration human-readably, keeping precision proportional to
// magnitude so a long payload fetch and a fast step stay comparable at a glance.
func formatNs(ns int64) time.Duration {
	d := time.Duration(ns)
	switch {
	case d >= time.Second:
		return d.Round(10 * time.Millisecond)
	case d >= time.Millisecond:
		return d.Round(100 * time.Microsecond)
	case d >= time.Microsecond:
		return d.Round(time.Microsecond)
	default:
		return d // sub-µs: exact ns, never a misleading 0
	}
}

func share(part, total int64) string {
	if total <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", float64(part)/float64(total)*100)
}

// shortFuncName trims a function symbol to its last path segment (package.Func).
func shortFuncName(name string) string {
	if idx := strings.LastIndex(name, "/"); idx >= 0 {
		return name[idx+1:]
	}
	return name
}
