package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"
	hclog "github.com/hashicorp/go-hclog"
	hcplugin "github.com/hashicorp/go-plugin"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configload"
	"github.com/privateerproj/privateer-sdk/internal/interrupt"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

// The tests in this file run Run against real plugin subprocesses: this test
// binary started again with pluginProcessEnv set, which makes TestMain serve a
// plugin instead of running tests. The other Run tests pass runSequential and
// runParallel a fake runFunc, so these are the ones that cover starting a
// plugin, the go-plugin handshake, the Start call over RPC and the exit code
// the host settles on.
const (
	// pluginProcessEnv selects which plugin TestMain serves.
	pluginProcessEnv = "SDK_TEST_PLUGIN_PROCESS"
	// rawCodeEnv and rawErrEnv set what the raw plugin's Start returns.
	rawCodeEnv = "SDK_TEST_PLUGIN_CODE"
	rawErrEnv  = "SDK_TEST_PLUGIN_ERR"
	// startedDirEnv and targetEnv make every plugin process, whatever its
	// mode, create startedDirEnv/<targetEnv> as soon as it starts, so a test
	// can tell a plugin that never started from one that started and failed.
	startedDirEnv = "SDK_TEST_PLUGIN_STARTED_DIR"
	targetEnv     = "SDK_TEST_PLUGIN_TARGET"
	// barrierEnv makes each plugin process wait, after it records its start,
	// until that many plugin processes have started. Only a run that starts
	// them at the same time gets past it.
	barrierEnv = "SDK_TEST_PLUGIN_BARRIER"
	// changeFileEnv is the file the pluginkit plugin's change creates when it
	// is applied and removes when it is reverted. Applying it also creates
	// the file with an ".applied" suffix, which the revert leaves.
	changeFileEnv = "SDK_TEST_PLUGIN_CHANGE_FILE"
	// rawBusyEnv makes the raw plugin's Start, or the pluginkit plugin's
	// "change-then-wait" step, create the file it names and then stay busy,
	// like a long evaluation: for rawBusyFor, or busyForEnv when it is set.
	rawBusyEnv = "SDK_TEST_PLUGIN_BUSY_FILE"
	busyForEnv = "SDK_TEST_PLUGIN_BUSY_FOR"
	// interruptedFileEnv makes the plugin process create the file it names
	// once it has recorded an interrupt, so a test knows the interrupt landed.
	interruptedFileEnv = "SDK_TEST_PLUGIN_INTERRUPTED_FILE"

	// processPlugin is a plugin built with pluginkit, like a real one.
	processPlugin = "pluginkit"
	// rawPlugin serves shared.Plugin directly and returns rawCodeEnv and
	// rawErrEnv from Start, so the host can be sent any code.
	rawPlugin = "raw"
	// crashPlugin exits before the handshake.
	crashPlugin = "crash"

	processCatalog = "process-catalog"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(pluginProcessEnv); mode != "" {
		if mode == sayProcess {
			if _, err := fmt.Println("subprocess output"); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
		if mode == harnessProcess || mode == idleHarnessProcess {
			os.Exit(runHarnessProcess(mode))
		}
		if err := holdAliveLock(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(InternalError)
		}
		if err := recordStart(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(InternalError)
		}
		if path := os.Getenv(interruptedFileEnv); path != "" {
			go reportInterrupt(path)
		}
		os.Exit(servePluginProcess(mode))
	}
	os.Exit(m.Run())
}

// recordStart creates this plugin process's start marker, holding its PID,
// and then waits at the barrier, when the test asked for one.
func recordStart() error {
	dir := os.Getenv(startedDirEnv)
	if dir == "" {
		return nil
	}
	if err := os.WriteFile(filepath.Join(dir, os.Getenv(targetEnv)), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		return err
	}
	want, _ := strconv.Atoi(os.Getenv(barrierEnv))
	if want == 0 {
		return nil
	}
	deadline := time.Now().Add(barrierTimeout)
	for {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) >= want {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("barrier: %d of %d plugin processes started within %s", len(entries), want, barrierTimeout)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// reportInterrupt creates the file at path once the plugin process has
// recorded an interrupt.
func reportInterrupt(path string) {
	for !interrupt.Received() {
		time.Sleep(5 * time.Millisecond)
	}
	_ = os.WriteFile(path, nil, 0o600)
}

// barrierTimeout bounds the wait at the barrier, well inside go-plugin's
// one minute handshake timeout.
const barrierTimeout = 20 * time.Second

// servePluginProcess runs in the plugin subprocess and returns its exit
// code. Serving returns normally once the host ends the session after Start,
// which is the usual way out; the other returns are for a plugin that could
// not be set up or served.
func servePluginProcess(mode string) int {
	switch mode {
	case processPlugin:
		orchestrator := &pluginkit.EvaluationOrchestrator{
			PluginName:    "process-plugin",
			PluginUri:     "github.com/privateerproj/process-plugin",
			PluginVersion: "1.0.0",
		}
		orchestrator.AddLoader(func(cfg *config.Config) (any, error) {
			if cfg.GetString("loader") == "fail" {
				return nil, errors.New("test loader failed")
			}
			return cfg, nil
		})
		orchestrator.AddRequiredVars([]string{"outcome"})
		orchestrator.AddChangeManager(fileChange())
		if err := orchestrator.AddReferenceCatalogs("catalogs", os.DirFS(filepath.Join("testdata", "plugin-process"))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return InternalError
		}
		steps := map[string][]gemara.AssessmentStep{"PROC.C01.TR01": {outcomeStep}}
		if err := orchestrator.AddEvaluationSuite(processCatalog, nil, steps); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return InternalError
		}
		twoControls := map[string][]gemara.AssessmentStep{"TWO.C01.TR01": {outcomeStep}, "TWO.C02.TR01": {secondControlStep}}
		if err := orchestrator.AddEvaluationSuite(twoControlCatalog, nil, twoControls); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return InternalError
		}
		cmd := NewPluginCommands("process-plugin", "1.0.0", "abc1234", "2026-01-01T00:00:00Z", orchestrator)
		cmd.SetArgs(os.Args[1:])
		if err := cmd.Execute(); err != nil {
			return BadUsage
		}
		return TestPass
	case rawPlugin:
		shared.Serve("raw-plugin", &shared.ServeOpts{Plugin: rawStart{}})
		return TestPass
	case crashPlugin:
		fmt.Fprintln(os.Stderr, "crash plugin exiting before the handshake")
		return 2
	}
	fmt.Fprintf(os.Stderr, "unknown %s %q\n", pluginProcessEnv, mode)
	return BadUsage
}

// outcomeStep reports the result named by the target's outcome var. The
// "reviewers" outcome is a check that reads typed vars: it fails when strict
// is on and the one reviewer it finds is fewer than min_reviewers.
func outcomeStep(payload any) (gemara.Result, string, gemara.ConfidenceLevel) {
	cfg := payload.(*config.Config)
	switch outcome := cfg.GetString("outcome"); outcome {
	case "reviewers":
		if cfg.GetBool("strict") && 1 < cfg.GetInt("min_reviewers") {
			return gemara.Failed, fmt.Sprintf("1 reviewer, %d required", cfg.GetInt("min_reviewers")), gemara.High
		}
		return gemara.Passed, fmt.Sprintf("1 reviewer, %d required, strict %v", cfg.GetInt("min_reviewers"), cfg.GetBool("strict")), gemara.High
	case "pass":
		return gemara.Passed, "test step passed", gemara.High
	case "fail":
		return gemara.Failed, "test step failed", gemara.High
	case "review":
		return gemara.NeedsReview, "test step needs review", gemara.Low
	case "loglevel":
		want := cfg.GetString("want_loglevel")
		if cfg.LogLevel != want {
			return gemara.Failed, fmt.Sprintf("loglevel = %q, want %q", cfg.LogLevel, want), gemara.High
		}
		return gemara.Passed, fmt.Sprintf("loglevel = %q", cfg.LogLevel), gemara.High
	case "panic":
		panic("test step panicked")
	case "hang":
		// Longer than any test waits: only a timeout ends it.
		time.Sleep(10 * time.Minute)
		return gemara.Unknown, "test step woke from a hang", gemara.Undetermined
	case "slow":
		d, err := time.ParseDuration(payload.(*config.Config).GetString("sleep"))
		if err != nil {
			return gemara.Unknown, "test step got sleep " + payload.(*config.Config).GetString("sleep"), gemara.Undetermined
		}
		time.Sleep(d)
		return gemara.Passed, "test step passed after " + d.String(), gemara.High
	case "change-then-wait":
		if ok, _ := processChanges.Apply("file", "", nil); !ok {
			return gemara.Unknown, "the change was refused", gemara.Undetermined
		}
		if err := stayBusy(); err != nil {
			return gemara.Unknown, err.Error(), gemara.Undetermined
		}
		return gemara.Passed, "applied the change and finished", gemara.High
	case "change-then-lose-harness":
		if ok, _ := processChanges.Apply("file", "", nil); !ok {
			return gemara.Unknown, "the change was refused", gemara.Undetermined
		}
		if err := outliveHarness(cfg.GetString("write_to")); err != nil {
			return gemara.Unknown, err.Error(), gemara.Undetermined
		}
		return gemara.Passed, "applied the change and finished", gemara.High
	case "change-then-panic":
		if ok, _ := processChanges.Apply("file", "", nil); !ok {
			return gemara.Unknown, "the change was refused", gemara.Undetermined
		}
		panic("test step panicked after a change")
	default:
		return gemara.Unknown, "test step got outcome " + outcome, gemara.Undetermined
	}
}

// processChanges is the pluginkit plugin's change manager, for its steps.
var processChanges *pluginkit.ChangeManager

// fileChange returns a change manager with one change, "file", that creates
// the file changeFileEnv names and removes it when reverted.
func fileChange() *pluginkit.ChangeManager {
	path := os.Getenv(changeFileEnv)
	change := pluginkit.Change{TargetName: "process-target", Description: "create the change file"}
	change.AddFunctions(func(any) (any, error) {
		if err := os.WriteFile(path+".applied", nil, 0o600); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(path, nil, 0o600)
	}, func(any) error {
		if os.Getenv(revertSubprocessEnv) != "" {
			if err := runSubprocesses(); err != nil {
				return err
			}
		}
		return os.Remove(path)
	})
	processChanges = &pluginkit.ChangeManager{}
	processChanges.AddChange("file", change)
	return processChanges
}

// rawStart returns whatever rawCodeEnv and rawErrEnv ask for.
type rawStart struct{}

func (rawStart) Start() (int, error) {
	if err := stayBusy(); err != nil {
		return InternalError, err
	}
	code, _ := strconv.Atoi(os.Getenv(rawCodeEnv))
	if msg := os.Getenv(rawErrEnv); msg != "" {
		return code, errors.New(msg)
	}
	return code, nil
}

// rawBusyFor is how long a busy plugin stays busy by default. A test that
// kills the plugin waits far less than this for Run to return.
const rawBusyFor = time.Minute

// stayBusy creates the file rawBusyEnv names, when it is set, and then stays
// busy for rawBusyFor or busyForEnv.
func stayBusy() error {
	path := os.Getenv(rawBusyEnv)
	if path == "" {
		return nil
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		return err
	}
	busyFor := rawBusyFor
	if d, err := time.ParseDuration(os.Getenv(busyForEnv)); err == nil {
		busyFor = d
	}
	time.Sleep(busyFor)
	return nil
}

// processTarget is one target of a run: the plugin that serves it and the
// vars its config gives it.
type processTarget struct {
	name     string
	mode     string
	loglevel string
	catalog  string // processCatalog when empty
	vars     map[string]any
	env      []string
}

// processRun sets up a host run of targets: a config file, a results
// directory and one PluginPkg per target whose command starts this test
// binary as the target's plugin.
type processRun struct {
	t       *testing.T
	results string
	started string
	pkgs    []*PluginPkg
	log     strings.Builder
}

func newProcessRun(t *testing.T, targets ...processTarget) *processRun {
	t.Helper()
	resetViper()
	t.Cleanup(resetViper)

	dir := t.TempDir()
	r := &processRun{t: t, results: filepath.Join(dir, "results"), started: filepath.Join(dir, "started")}
	if err := os.Mkdir(r.started, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgTargets := map[string]any{}
	for _, tg := range targets {
		catalog := tg.catalog
		if catalog == "" {
			catalog = processCatalog
		}
		entry := map[string]any{
			"plugin": "test/" + tg.mode,
			"policy": map[string]any{"catalogs": []string{catalog}, "applicability": []string{"default"}},
			"vars":   tg.vars,
		}
		if tg.loglevel != "" {
			entry["loglevel"] = tg.loglevel
		}
		cfgTargets[tg.name] = entry
	}
	data, err := json.Marshal(map[string]any{"targets": cfgTargets})
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	// queueCmd passes these to the plugin. pvtr sets them from its run flags,
	// where write defaults to true.
	viper.Set("config", cfgPath)
	viper.Set("loglevel", "error")
	viper.Set("write", true)
	viper.Set("output", "json")
	viper.Set("write-directory", r.results)
	viper.Set("binaries-path", filepath.Join(dir, "bin"))

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range targets {
		pkg := &PluginPkg{
			Name:          "test/" + tg.mode,
			Path:          self,
			ServiceTarget: tg.name,
			Installed:     true,
			Requested:     true,
		}
		pkg.queueCmd()
		pkg.Command.Env = append(pkg.Command.Env,
			pluginProcessEnv+"="+tg.mode,
			startedDirEnv+"="+r.started,
			targetEnv+"="+tg.name,
		)
		pkg.Command.Env = append(pkg.Command.Env, tg.env...)
		r.pkgs = append(r.pkgs, pkg)
	}
	return r
}

// run runs every target through Run and returns the exit code.
func (r *processRun) run() int {
	return r.runContext(context.Background())
}

// runContext runs every target through RunContext and returns the exit code.
func (r *processRun) runContext(ctx context.Context) int {
	logger := hclog.New(&hclog.LoggerOptions{Output: &r.log, Level: hclog.Error})
	return RunContext(ctx, logger, func() []*PluginPkg { return r.pkgs })
}

// waitFor waits for the file at path to appear.
func waitFor(t *testing.T, path, what string, log *strings.Builder) {
	t.Helper()
	deadline := time.Now().Add(barrierTimeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never happened; log:\n%s", what, log.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ranPlugin reports whether the target's plugin process started.
func (r *processRun) ranPlugin(target string) bool {
	r.t.Helper()
	_, err := os.Stat(filepath.Join(r.started, target))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		r.t.Fatal(err)
	}
	return err == nil
}

// setEnv adds an environment variable to every target's plugin process.
func (r *processRun) setEnv(kv string) {
	for _, pkg := range r.pkgs {
		pkg.Command.Env = append(pkg.Command.Env, kv)
	}
}

// result reads the result of PROC.C01.TR01 from the target's results file,
// or returns "" when the target wrote none.
func (r *processRun) result(target string) string {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.results, target, target+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		r.t.Fatal(err)
	}
	var results struct {
		Suites []struct {
			CatalogID          string `json:"catalog-id"`
			ControlEvaluations struct {
				Evaluations []struct {
					AssessmentLogs []struct {
						Requirement struct {
							EntryID string `json:"entry-id"`
						} `json:"requirement"`
						Result string `json:"result"`
					} `json:"assessment-logs"`
				} `json:"evaluations"`
			} `json:"control-evaluations"`
		} `json:"evaluation-suites"`
	}
	if err := json.Unmarshal(data, &results); err != nil {
		r.t.Fatalf("results of %s do not parse: %v", target, err)
	}
	for _, suite := range results.Suites {
		for _, eval := range suite.ControlEvaluations.Evaluations {
			for _, log := range eval.AssessmentLogs {
				if suite.CatalogID == processCatalog && log.Requirement.EntryID == "PROC.C01.TR01" {
					return log.Result
				}
			}
		}
	}
	r.t.Fatalf("results of %s have no PROC.C01.TR01", target)
	return ""
}

func outcome(o string) map[string]any { return map[string]any{"outcome": o} }

func TestRun_PluginProcess(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome string
		code    int
		result  string
	}{
		{"passing step", "pass", TestPass, "Passed"},
		{"failing step", "fail", TestFail, "Failed"},
		{"step that needs review", "review", TestFail, "Needs Review"},
		{"step with an unknown result", "other", TestFail, "Unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome(tc.outcome)})
			if code := r.run(); code != tc.code {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, tc.code, r.log.String())
			}
			if got := r.result("svc"); got != tc.result {
				t.Errorf("PROC.C01.TR01 = %q, want %q", got, tc.result)
			}
			pkg := r.pkgs[0]
			if pkg.Successful != (tc.code == TestPass) {
				t.Errorf("Successful = %v for exit %d", pkg.Successful, tc.code)
			}
		})
	}
}

// A step that panics after applying a change still fails the run, but the
// plugin reverts the change before its process dies.
func TestRun_PluginProcessPanicRevertsChange(t *testing.T) {
	changeFile := filepath.Join(t.TempDir(), "change")
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome("change-then-panic"),
		env: []string{"PVTR_INVASIVE=true", changeFileEnv + "=" + changeFile}})
	if code := r.run(); code != InternalError {
		t.Fatalf("exit = %d, want InternalError; log:\n%s", code, r.log.String())
	}
	if _, err := os.Stat(changeFile + ".applied"); err != nil {
		t.Fatalf("the step never applied its change: %v; log:\n%s", err, r.log.String())
	}
	if _, err := os.Stat(changeFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the change is still on the target after the plugin crashed (stat: %v)", err)
	}
}

// Plugins ignore SIGINT, so a harness stops them on Ctrl-C with
// hcplugin.CleanupClients. That only reaches the clients Run made managed:
// a plugin busy in Start must be killed, and Run must return, well before
// the plugin would have finished on its own.
func TestRun_PluginProcessStoppedByCleanupClients(t *testing.T) {
	busy := filepath.Join(t.TempDir(), "busy")
	r := newProcessRun(t, processTarget{name: "svc", mode: rawPlugin, env: []string{rawBusyEnv + "=" + busy}})

	done := make(chan int, 1)
	go func() { done <- r.run() }()

	waitFor(t, busy, "the plugin entering Start", &r.log)

	hcplugin.CleanupClients()
	select {
	case code := <-done:
		if code != InternalError {
			t.Errorf("exit = %d, want InternalError for a plugin killed in Start; log:\n%s", code, r.log.String())
		}
		if r.pkgs[0].Successful {
			t.Error("a plugin killed in Start was marked successful")
		}
	case <-time.After(rawBusyFor / 3):
		t.Fatal("Run still waits on a plugin after hcplugin.CleanupClients: the plugin was not killed")
	}
}

// Cancelling a run while an invasive plugin is busy interrupts the plugin
// instead of killing it: it finishes the control, reverts its change and
// returns Aborted, and the target queued after it never starts.
func TestRun_PluginProcessCancelRevertsChange(t *testing.T) {
	dir := t.TempDir()
	busy, changeFile := filepath.Join(dir, "busy"), filepath.Join(dir, "change")
	r := newProcessRun(t,
		processTarget{name: "svc", mode: processPlugin, vars: outcome("change-then-wait"), env: []string{
			"PVTR_INVASIVE=true", changeFileEnv + "=" + changeFile, rawBusyEnv + "=" + busy, busyForEnv + "=1s"}},
		processTarget{name: "after", mode: processPlugin, vars: outcome("pass")})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- r.runContext(ctx) }()
	waitFor(t, busy, "the step applying its change", &r.log)
	cancel()

	if code := <-done; code != Aborted {
		t.Errorf("exit = %d, want Aborted; log:\n%s", code, r.log.String())
	}
	if _, err := os.Stat(changeFile + ".applied"); err != nil {
		t.Fatalf("the step never applied its change: %v", err)
	}
	if _, err := os.Stat(changeFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the change is still on the target after the cancel (stat: %v)", err)
	}
	if r.ranPlugin("after") {
		t.Error("the target queued after the cancel started")
	}
	// The interrupt itself cannot be sent on Windows; there the plugin
	// finishes its run, which also reverts, and the run is still Aborted.
	if runtime.GOOS != "windows" {
		if err := r.pkgs[0].Error; err == nil || !strings.Contains(err.Error(), "interrupted") {
			t.Errorf("plugin error = %v, want the plugin to report that it was interrupted", err)
		}
	}
	if got := r.result("svc"); got != "Passed" {
		t.Errorf("PROC.C01.TR01 = %q, want the control that was running to finish as Passed", got)
	}
}

// A plugin built without the interrupt handling ignores the interrupt, as
// go-plugin servers do, and finishes its run. The run still exits Aborted.
func TestRun_PluginProcessCancelLetsAnOlderPluginFinish(t *testing.T) {
	busy := filepath.Join(t.TempDir(), "busy")
	r := newProcessRun(t, processTarget{name: "svc", mode: rawPlugin, env: []string{rawBusyEnv + "=" + busy, busyForEnv + "=1s"}})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- r.runContext(ctx) }()
	waitFor(t, busy, "the plugin entering Start", &r.log)
	cancel()

	if code := <-done; code != Aborted {
		t.Errorf("exit = %d, want Aborted; log:\n%s", code, r.log.String())
	}
	if !r.pkgs[0].Successful {
		t.Errorf("the plugin did not finish its run; error: %v", r.pkgs[0].Error)
	}
}

// A run cancelled before it starts runs no plugin.
func TestRun_PluginProcessCancelledBeforeStart(t *testing.T) {
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome("pass")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if code := r.runContext(ctx); code != Aborted {
		t.Errorf("exit = %d, want Aborted; log:\n%s", code, r.log.String())
	}
	if r.ranPlugin("svc") {
		t.Error("a plugin started after the run was cancelled")
	}
}

// A cancel that lands while a plugin is starting, after the run checked for
// one but before Start, stops that plugin before it runs anything.
func TestRun_PluginProcessCancelledWhileStarting(t *testing.T) {
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome("pass")})
	// Hold the plugin before its handshake until a second file appears.
	r.setEnv(barrierEnv + "=2")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- r.runContext(ctx) }()
	waitFor(t, filepath.Join(r.started, "svc"), "the plugin process starting", &r.log)
	cancel()
	if err := os.WriteFile(filepath.Join(r.started, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if code := <-done; code != Aborted {
		t.Errorf("exit = %d, want Aborted; log:\n%s", code, r.log.String())
	}
	if got := r.result("svc"); got != "" {
		t.Errorf("PROC.C01.TR01 = %q, want no results: the plugin should not have run", got)
	}
	if err := r.pkgs[0].Error; err == nil || !strings.Contains(err.Error(), "cancelled before it started") {
		t.Errorf("plugin error = %v, want the cancel recorded", err)
	}
}

// An interrupt that reaches a served plugin before Start, when go-plugin's
// Serve would swallow it, still stops the run: Start evaluates nothing and
// returns Aborted.
func TestRun_PluginProcessInterruptedBeforeStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot send an interrupt to another process")
	}
	interrupted := filepath.Join(t.TempDir(), "interrupted")
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome("pass"),
		env: []string{interruptedFileEnv + "=" + interrupted}})
	pkg := r.pkgs[0]
	client := newClient(pkg.Command, hclog.NewNullLogger())
	t.Cleanup(client.Kill)
	rpcClient, err := client.Client()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := rpcClient.Dispense(shared.PluginName)
	if err != nil {
		t.Fatal(err)
	}

	if err := pkg.Command.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	waitFor(t, interrupted, "the plugin recording the interrupt", &r.log)

	code, err := raw.(shared.Pluginer).Start()
	if code != Aborted {
		t.Errorf("Start = %d, want Aborted", code)
	}
	if err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Errorf("Start error = %v, want the plugin to report that it was interrupted", err)
	}
	if got := r.result("svc"); got != "" {
		t.Errorf("PROC.C01.TR01 = %q, want no results: the run should not have started", got)
	}
}

func TestRun_PluginProcessFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target processTarget
		code   int
		errMsg string
	}{
		{
			name:   "missing required var",
			target: processTarget{name: "svc", mode: processPlugin, vars: map[string]any{"unrelated": "x"}},
			code:   InternalError,
			errMsg: "missing required variables: [outcome]",
		},
		{
			name:   "loader error",
			target: processTarget{name: "svc", mode: processPlugin, vars: map[string]any{"outcome": "pass", "loader": "fail"}},
			code:   InternalError,
			errMsg: "test loader failed",
		},
		{
			// Nothing in the plugin recovers a step panic, so the process
			// dies mid-Start and the host sees the RPC connection drop.
			name:   "plugin process dies during Start",
			target: processTarget{name: "svc", mode: processPlugin, vars: outcome("panic")},
			code:   InternalError,
			errMsg: "plugin svc: unexpected EOF",
		},
		{
			name:   "unknown exit code",
			target: processTarget{name: "svc", mode: rawPlugin, env: []string{rawCodeEnv + "=42"}},
			code:   InternalError,
			errMsg: "returned unknown exit code 42",
		},
		{
			name:   "TestPass with an error",
			target: processTarget{name: "svc", mode: rawPlugin, env: []string{rawCodeEnv + "=0", rawErrEnv + "=start failed"}},
			code:   InternalError,
			errMsg: "plugin svc: start failed",
		},
		{
			name:   "TestFail with an error keeps TestFail",
			target: processTarget{name: "svc", mode: rawPlugin, env: []string{rawCodeEnv + "=1", rawErrEnv + "=controls failed"}},
			code:   TestFail,
			errMsg: "plugin svc: controls failed",
		},
		{
			name:   "plugin that exits before the handshake",
			target: processTarget{name: "svc", mode: crashPlugin},
			code:   InternalError,
			errMsg: "internal error while initializing svc RPC client",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRun(t, tc.target)
			if code := r.run(); code != tc.code {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, tc.code, r.log.String())
			}
			if !strings.Contains(r.log.String(), tc.errMsg) {
				t.Errorf("host log does not contain %q:\n%s", tc.errMsg, r.log.String())
			}
			if r.pkgs[0].Successful {
				t.Error("a failed plugin is marked Successful")
			}
			if got := r.result("svc"); got != "" && tc.target.mode == processPlugin {
				t.Errorf("a failed run wrote results: PROC.C01.TR01 = %q", got)
			}
		})
	}
}

func TestRun_PluginProcessMerge(t *testing.T) {
	targets := func() []processTarget {
		return []processTarget{
			{name: "passing", mode: processPlugin, vars: outcome("pass")},
			{name: "failing", mode: processPlugin, vars: outcome("fail")},
			{name: "reviewing", mode: processPlugin, vars: outcome("review")},
		}
	}

	// BadUsage sits between TestFail results, so the run's code tells the
	// merge rules apart: the most severe code wins (BadUsage), where keeping
	// the last code or the first failure would both give TestFail.
	mixed := func() []processTarget {
		return []processTarget{
			{name: "passing", mode: processPlugin, vars: outcome("pass")},
			{name: "failing", mode: processPlugin, vars: outcome("fail")},
			{name: "usage", mode: rawPlugin, env: []string{rawCodeEnv + "=" + strconv.Itoa(BadUsage)}},
			{name: "reviewing", mode: processPlugin, vars: outcome("review")},
		}
	}
	for _, concurrency := range []int{1, 4} {
		t.Run(fmt.Sprintf("the most severe code wins, concurrency %d", concurrency), func(t *testing.T) {
			r := newProcessRun(t, mixed()...)
			viper.Set("concurrency", concurrency)
			if code := r.run(); code != BadUsage {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, BadUsage, r.log.String())
			}
			for target, want := range map[string]string{"passing": "Passed", "failing": "Failed", "reviewing": "Needs Review"} {
				if got := r.result(target); got != want {
					t.Errorf("%s: PROC.C01.TR01 = %q, want %q", target, got, want)
				}
			}
			if !r.ranPlugin("usage") {
				t.Error("the BadUsage plugin never started")
			}
		})
	}

	t.Run("concurrency 3 runs the plugins at the same time", func(t *testing.T) {
		r := newProcessRun(t, targets()...)
		// Each plugin waits until all three have started, which only a run
		// that starts them together gets past.
		r.setEnv(barrierEnv + "=3")
		viper.Set("concurrency", 3)
		if code := r.run(); code != TestFail {
			t.Fatalf("exit = %d, want %d; log:\n%s", code, TestFail, r.log.String())
		}
		for target, want := range map[string]string{"passing": "Passed", "failing": "Failed", "reviewing": "Needs Review"} {
			if got := r.result(target); got != want {
				t.Errorf("%s: PROC.C01.TR01 = %q, want %q", target, got, want)
			}
		}
	})

	t.Run("a plugin process that dies during Start does not stop the next plugin", func(t *testing.T) {
		r := newProcessRun(t,
			processTarget{name: "broken", mode: processPlugin, vars: outcome("panic")},
			processTarget{name: "after", mode: processPlugin, vars: outcome("pass")},
		)
		if code := r.run(); code != InternalError {
			t.Fatalf("exit = %d, want %d; log:\n%s", code, InternalError, r.log.String())
		}
		if got := r.result("after"); got != "Passed" {
			t.Errorf("the plugin after the broken one: PROC.C01.TR01 = %q, want Passed", got)
		}
	})

	t.Run("a plugin that cannot start stops a sequential run", func(t *testing.T) {
		r := newProcessRun(t,
			processTarget{name: "crashing", mode: crashPlugin},
			processTarget{name: "after", mode: processPlugin, vars: outcome("pass")},
		)
		if code := r.run(); code != InternalError {
			t.Fatalf("exit = %d, want %d; log:\n%s", code, InternalError, r.log.String())
		}
		if !r.ranPlugin("crashing") {
			t.Fatal("the crashing plugin never started, so this run proves nothing")
		}
		if r.ranPlugin("after") {
			t.Error("the plugin after the crash started")
		}
	})

	t.Run("a target runs only its own plugin", func(t *testing.T) {
		r := newProcessRun(t, targets()...)
		viper.Set("target", "passing")
		if code := r.run(); code != TestPass {
			t.Fatalf("exit = %d, want %d; log:\n%s", code, TestPass, r.log.String())
		}
		if got := r.result("passing"); got != "Passed" {
			t.Errorf("passing: PROC.C01.TR01 = %q, want Passed", got)
		}
		if !r.ranPlugin("passing") {
			t.Error("the target's own plugin never started")
		}
		for _, other := range []string{"failing", "reviewing"} {
			if r.ranPlugin(other) {
				t.Errorf("%s started outside the target", other)
			}
		}
	})
}

// TestRun_PluginProcessLogLevelPrecedence runs a real plugin subprocess through
// go-plugin's Client.Start to verify that SkipHostEnv preserves the harness's
// PVTR_LOGLEVEL override even when the host environment already exports
// PVTR_LOGLEVEL.
func TestRun_PluginProcessLogLevelPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		hostEnv  string
		flagArgs []string
		want     string
	}{
		{
			name:     "explicit --loglevel beats exported host PVTR_LOGLEVEL and target loglevel",
			hostEnv:  "info",
			flagArgs: []string{"--loglevel=debug"},
			want:     "debug",
		},
		{
			name:    "exported host PVTR_LOGLEVEL beats target loglevel when --loglevel is unset",
			hostEnv: "info",
			want:    "info",
		},
		{
			name: "target loglevel applies when neither --loglevel nor PVTR_LOGLEVEL is set",
			want: "warn",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PVTR_LOGLEVEL", tc.hostEnv)
			t.Cleanup(func() { configload.BindBaseFlags(nil) })

			r := newProcessRun(t, processTarget{
				name:     "svc",
				mode:     processPlugin,
				loglevel: "warn",
				vars:     map[string]any{"outcome": "loglevel", "want_loglevel": tc.want},
			})

			root := &cobra.Command{Use: "pvtr"}
			SetBase(root)
			if err := root.PersistentFlags().Parse(tc.flagArgs); err != nil {
				t.Fatalf("Parse(%v): %v", tc.flagArgs, err)
			}
			// Rebuild the queued command now that Cobra flags have been parsed.
			r.pkgs[0].queueCmd()
			r.pkgs[0].Command.Env = append(r.pkgs[0].Command.Env,
				pluginProcessEnv+"="+processPlugin,
				startedDirEnv+"="+r.started,
				targetEnv+"=svc",
			)

			if code := r.run(); code != TestPass {
				t.Fatalf("exit = %d, want %d; result = %q; log:\n%s", code, TestPass, r.result("svc"), r.log.String())
			}
		})
	}

	t.Run("caller-supplied command with nil Env inherits host environment", func(t *testing.T) {
		r := newProcessRun(t, processTarget{
			name:     "svc",
			mode:     processPlugin,
			loglevel: "warn",
			vars:     map[string]any{"outcome": "loglevel", "want_loglevel": "info"},
		})
		t.Setenv("PVTR_LOGLEVEL", "info")
		t.Setenv("PVTR_WRITE", "true")
		t.Setenv("PVTR_OUTPUT", "json")
		t.Setenv("PVTR_WRITE_DIRECTORY", r.results)
		t.Setenv(pluginProcessEnv, processPlugin)
		t.Setenv(startedDirEnv, r.started)
		t.Setenv(targetEnv, "svc")

		// Replace the queued command with one that has Env == nil, matching an
		// SDK embedder supplying its own exec.Command via getPlugins.
		r.pkgs[0].Command = exec.Command(r.pkgs[0].Path, r.pkgs[0].Command.Args[1:]...)

		if code := r.run(); code != TestPass {
			t.Fatalf("exit = %d, want %d; result = %q; log:\n%s", code, TestPass, r.result("svc"), r.log.String())
		}
	})
}
