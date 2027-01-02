package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/install"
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
			"must exist in the config file so the plugin has its vars, catalogs, and applicability. " +
			"With --json, the report goes to stdout and plugin console output goes to stderr.",
		Args: cobra.ExactArgs(1),
		// runtime failures shouldn't reprint usage text
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			// An unreadable config would read as require-signed-plugins off
			// and as a target with no vars, so refuse before resolving or
			// exec'ing the binary, as run and the other commands do.
			if err := install.EnsureConfigLoaded(); err != nil {
				return err
			}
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

			pluginStdout := os.Stdout
			if jsonOut {
				pluginStdout = os.Stderr
			}
			report, exitCode, err := runBenchmark(cmd.Context(), binPath, service, writeDir, payloadOnly, limit, pluginStdout)
			if err != nil {
				// Keep the code the run ended with, such as InternalError
				// for a plugin stopped at its timeout. A run that ended
				// TestPass still failed to benchmark, so it exits 1.
				if exitCode != TestPass {
					return &ExitCodeError{Code: exitCode, Err: err}
				}
				return err
			}

			outputErr := writeBenchmarkOutput(cmd, writerFn, report, exitCode, writeDir, jsonOut)
			// Preserve the plugin failure if writing the breakdown also fails.
			return errors.Join(benchmarkRunError(exitCode), outputErr)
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

// writeBenchmarkOutput delivers the report after the plugin run has finished.
func writeBenchmarkOutput(cmd *cobra.Command, writerFn func() Writer, report *pluginkit.BenchmarkReport, exitCode int, writeDir string, jsonOut bool) error {
	if jsonOut {
		data, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return fmt.Errorf("marshaling benchmark report: %w", err)
		}
		if _, err := fmt.Fprintln(cmd.OutOrStdout(), string(data)); err != nil {
			return fmt.Errorf("writing benchmark report: %w", err)
		}
		return nil
	}

	w := writerFn()
	if err := errors.Join(renderBenchmark(w, report, exitCode, writeDir), w.Flush()); err != nil {
		return fmt.Errorf("writing benchmark report: %w", err)
	}
	return nil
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

// benchmarkPluginCmd builds the plugin subprocess for pvtr benchmark,
// forwarding an explicitly passed --loglevel via PVTR_LOGLEVEL rather than as
// a CLI flag so plugins launched by older pvtr releases keep per-target config.
func benchmarkPluginCmd(binPath, service, writeDir string, payloadOnly bool) *exec.Cmd {
	cmd := exec.Command(binPath,
		fmt.Sprintf("--config=%s", viper.GetString("config")),
		fmt.Sprintf("--service=%s", service),
		fmt.Sprintf("--write-directory=%s", writeDir),
	)
	// Deliberately env, not a flag: viper's AutomaticEnv maps these to the
	// benchmark / benchmark-payload-only config keys, so they follow normal
	// precedence without adding harness-only instrumentation to the flag set in
	// base.go — which every plugin would then advertise in its --help.
	cmd.Env = append(os.Environ(), "PVTR_BENCHMARK=true")
	if payloadOnly {
		cmd.Env = append(cmd.Env, "PVTR_BENCHMARK_PAYLOAD_ONLY=true")
	}
	if lvl, ok := configload.ChangedFlagValue("loglevel"); ok {
		if lvl = strings.TrimSpace(lvl); lvl != "" {
			cmd.Env = append(cmd.Env, "PVTR_LOGLEVEL="+lvl)
		}
	}
	return cmd
}

func benchmarkClientConfig(pluginCmd *exec.Cmd, logger hclog.Logger, pluginStdout io.Writer) *hcplugin.ClientConfig {
	return &hcplugin.ClientConfig{
		HandshakeConfig: shared.GetHandshakeConfig(),
		Plugins:         map[string]hcplugin.Plugin{shared.PluginName: &shared.Plugin{}},
		Cmd:             pluginCmd,
		Logger:          logger,
		SyncStdout:      pluginStdout,
		SyncStderr:      os.Stderr,
		// benchmarkPluginCmd already seeds cmd.Env from os.Environ() before
		// appending PVTR_* overrides; skip go-plugin's second os.Environ()
		// append so exported host env vars cannot overwrite them.
		SkipHostEnv: true,
		// Managed, like the run client, so hcplugin.CleanupClients can stop
		// the plugin when the harness is interrupted.
		Managed: true,
	}
}

// runBenchmark executes the plugin once in benchmark mode and returns the
// report it wrote. Failed controls are not errors — benchmarking a failing run
// is valid — so the plugin's exit code is returned alongside the report.
//
// When ctx is done, it starts no plugin run, or asks the running plugin to
// stop the way pvtr run does, waits for it to revert its changes and exit,
// and returns an Aborted error: an interrupted run's timings are not a
// benchmark. Without this, the plugin went on running after the harness had
// exited.
//
// A plugin that runs longer than timeout is killed, since it may not answer an
// interrupt; 0 means no limit.
func runBenchmark(ctx context.Context, binPath, service, writeDir string, payloadOnly bool, timeout time.Duration, pluginStdout io.Writer) (_ *pluginkit.BenchmarkReport, _ int, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	reportPath := filepath.FromSlash(pluginkit.BenchmarkReportPath(writeDir, service))
	lock, err := lockBenchmarkOutput(ctx, filepath.Dir(reportPath))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, Aborted, &ExitCodeError{Code: Aborted, Err: fmt.Errorf("benchmark interrupted before acquiring its output lock: %w", err)}
		}
		return nil, InternalError, err
	}
	// Keep the lock until the report has been copied into memory and the
	// deferred client.Kill has stopped the plugin.
	defer func() {
		if unlockErr := lock.Close(); unlockErr != nil {
			err = errors.Join(err, fmt.Errorf("unlocking benchmark output %s: %w", lock.Path(), unlockErr))
		}
	}()
	if err := ctx.Err(); err != nil {
		return nil, Aborted, &ExitCodeError{Code: Aborted, Err: fmt.Errorf("benchmark interrupted before clearing its previous report: %w", err)}
	}
	// A reused --write-directory may hold an earlier run's report; clear it so a
	// run that produces none says so instead of presenting the stale file as its own.
	if err := os.Remove(reportPath); err != nil && !os.IsNotExist(err) {
		return nil, InternalError, fmt.Errorf("clearing previous benchmark report %s: %w", reportPath, err)
	}

	pluginCmd := benchmarkPluginCmd(binPath, service, writeDir, payloadOnly)

	logger := hclog.New(&hclog.LoggerOptions{
		Name:   "benchmark",
		Level:  hclog.LevelFromString(viper.GetString("loglevel")),
		Output: os.Stderr,
	})
	client := hcplugin.NewClient(benchmarkClientConfig(pluginCmd, logger, pluginStdout))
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
	// A cancel that came while the plugin was starting stops it here, before
	// it runs anything; the deferred Kill ends the process.
	if ctx.Err() != nil {
		return nil, Aborted, &ExitCodeError{Code: Aborted, Err: errors.New("benchmark interrupted before the plugin started its run")}
	}
	// From here on a cancel interrupts the plugin rather than killing it, so
	// it can revert its changes. Start returns once the plugin has stopped.
	stopInterrupting := context.AfterFunc(ctx, func() { interruptBenchmarkPlugin(logger, pluginCmd) })
	exitCode, startErr, timedOut := shared.StartWithin(plugin.Start, timeout, client.Kill)
	stopInterrupting()
	wallClock := time.Since(wallStart)
	if timedOut {
		return nil, exitCode, fmt.Errorf("plugin %w; it wrote no benchmark report", startErr)
	}
	exitCode = settleBenchmarkStart(logger, exitCode, startErr)
	if ctx.Err() != nil {
		return nil, Aborted, &ExitCodeError{Code: Aborted, Err: fmt.Errorf("benchmark interrupted: the plugin stopped with exit code %d, so it has no complete timings to report", exitCode)}
	}

	data, readErr := os.ReadFile(reportPath)
	report, err := parseBenchmarkReport(data, readErr, startErr, reportPath)
	if err != nil {
		return nil, exitCode, err
	}
	report.WallClockNs = wallClock.Nanoseconds()
	return report, exitCode, nil
}

// interruptBenchmarkPlugin asks the plugin to stop, as command.RunContext
// does for pvtr run. A plugin built with this SDK finishes the control it is
// on, reverts its changes and returns Aborted. One built before that ignores
// the interrupt, as go-plugin servers do, and finishes its run. Windows cannot
// send an interrupt to another process, so there the plugin finishes its run
// too.
func interruptBenchmarkPlugin(logger hclog.Logger, cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		logger.Debug(fmt.Sprintf("could not interrupt the plugin, so it finishes its run: %s", err))
		return
	}
	logger.Error("asked the plugin to stop; it reverts its changes before it exits")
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
func renderBenchmark(w Writer, report *pluginkit.BenchmarkReport, exitCode int, writeDir string) error {
	version := report.PluginVersion
	if version == "" {
		version = "unversioned"
	}
	if _, err := fmt.Fprintf(w, "Benchmark: %s (%s) service=%s\n", report.PluginName, version, report.ServiceName); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "Wall clock %v; plugin total %v; exit code %d; results in %s\n",
		formatNs(report.WallClockNs), formatNs(report.TotalDurationNs), exitCode, writeDir); err != nil {
		return err
	}
	if report.APICalls != nil {
		if _, err := fmt.Fprintf(w, "API calls reported by payload: %d\n", *report.APICalls); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w); err != nil {
		return err
	}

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

	if _, err := fmt.Fprintln(w, "SEGMENT\tFUNCTION\tDURATION\tSHARE"); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := fmt.Fprintf(w, "%s\t%s\t%v\t%s\n", row.label, row.detail, formatNs(row.durationNs), share(row.durationNs, report.TotalDurationNs)); err != nil {
			return err
		}
	}
	return nil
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
