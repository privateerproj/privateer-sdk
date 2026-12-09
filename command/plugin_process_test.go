package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"
	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

// The tests in this file run Run against real plugin subprocesses: this test
// binary started again with pluginProcessEnv set, which makes TestMain serve a
// plugin instead of running tests. The other Run tests replace runOne, so
// these are the ones that cover starting a plugin, the go-plugin handshake,
// the Start call over RPC and the exit code the host settles on.
const (
	// pluginProcessEnv selects which plugin TestMain serves.
	pluginProcessEnv = "SDK_TEST_PLUGIN_PROCESS"
	// rawCodeEnv and rawErrEnv set what the raw plugin's Start returns.
	rawCodeEnv = "SDK_TEST_PLUGIN_CODE"
	rawErrEnv  = "SDK_TEST_PLUGIN_ERR"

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
		os.Exit(servePluginProcess(mode))
	}
	os.Exit(m.Run())
}

// servePluginProcess runs in the plugin subprocess. It returns only when the
// plugin could not be served.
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
		if err := orchestrator.AddReferenceCatalogs("catalogs", os.DirFS(filepath.Join("testdata", "plugin-process"))); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return InternalError
		}
		steps := map[string][]gemara.AssessmentStep{"PROC.C01.TR01": {outcomeStep}}
		if err := orchestrator.AddEvaluationSuite(processCatalog, nil, steps); err != nil {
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

// outcomeStep reports the result named by the target's outcome var.
func outcomeStep(payload any) (gemara.Result, string, gemara.ConfidenceLevel) {
	switch outcome := payload.(*config.Config).GetString("outcome"); outcome {
	case "pass":
		return gemara.Passed, "test step passed", gemara.High
	case "fail":
		return gemara.Failed, "test step failed", gemara.High
	case "review":
		return gemara.NeedsReview, "test step needs review", gemara.Low
	case "panic":
		panic("test step panicked")
	default:
		return gemara.Unknown, "test step got outcome " + outcome, gemara.Undetermined
	}
}

// rawStart returns whatever rawCodeEnv and rawErrEnv ask for.
type rawStart struct{}

func (rawStart) Start() (int, error) {
	code, _ := strconv.Atoi(os.Getenv(rawCodeEnv))
	if msg := os.Getenv(rawErrEnv); msg != "" {
		return code, errors.New(msg)
	}
	return code, nil
}

// processTarget is one target of a run: the plugin that serves it and the
// vars its config gives it.
type processTarget struct {
	name string
	mode string
	vars map[string]any
	env  []string
}

// processRun sets up a host run of targets: a config file, a results
// directory and one PluginPkg per target whose command starts this test
// binary as the target's plugin.
type processRun struct {
	t       *testing.T
	results string
	pkgs    []*PluginPkg
	log     strings.Builder
}

func newProcessRun(t *testing.T, targets ...processTarget) *processRun {
	t.Helper()
	resetViper()
	t.Cleanup(resetViper)

	dir := t.TempDir()
	r := &processRun{t: t, results: filepath.Join(dir, "results")}
	cfgTargets := map[string]any{}
	for _, tg := range targets {
		cfgTargets[tg.name] = map[string]any{
			"plugin": "test/" + tg.mode,
			"policy": map[string]any{"catalogs": []string{processCatalog}, "applicability": []string{"default"}},
			"vars":   tg.vars,
		}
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
		pkg.Command.Env = append(pkg.Command.Env, pluginProcessEnv+"="+tg.mode)
		pkg.Command.Env = append(pkg.Command.Env, tg.env...)
		r.pkgs = append(r.pkgs, pkg)
	}
	return r
}

// run runs every target through Run and returns the exit code.
func (r *processRun) run() int {
	logger := hclog.New(&hclog.LoggerOptions{Output: &r.log, Level: hclog.Error})
	return Run(logger, func() []*PluginPkg { return r.pkgs })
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
			name:   "step panic",
			target: processTarget{name: "svc", mode: processPlugin, vars: outcome("panic")},
			code:   InternalError,
			errMsg: "plugin svc:",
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
	for _, concurrency := range []int{1, 3} {
		t.Run(fmt.Sprintf("concurrency %d", concurrency), func(t *testing.T) {
			r := newProcessRun(t, targets()...)
			viper.Set("concurrency", concurrency)
			if code := r.run(); code != TestFail {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, TestFail, r.log.String())
			}
			for target, want := range map[string]string{"passing": "Passed", "failing": "Failed", "reviewing": "Needs Review"} {
				if got := r.result(target); got != want {
					t.Errorf("%s: PROC.C01.TR01 = %q, want %q", target, got, want)
				}
			}
		})
	}

	t.Run("a plugin error does not stop the next plugin", func(t *testing.T) {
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
		if got := r.result("after"); got != "" {
			t.Errorf("the plugin after the crash ran: PROC.C01.TR01 = %q", got)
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
		for _, other := range []string{"failing", "reviewing"} {
			if got := r.result(other); got != "" {
				t.Errorf("%s ran outside the target: PROC.C01.TR01 = %q", other, got)
			}
		}
	})
}
