package command

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
)

// pluginPID reads the PID the target's plugin process recorded when it
// started.
func (r *processRun) pluginPID(target string) int {
	r.t.Helper()
	data, err := os.ReadFile(filepath.Join(r.started, target))
	if err != nil {
		r.t.Fatalf("no start marker for %s: %v", target, err)
	}
	pid, err := strconv.Atoi(string(data))
	if err != nil {
		r.t.Fatalf("start marker for %s holds %q", target, data)
	}
	return pid
}

// assertStopped checks the target's plugin process no longer exists.
func (r *processRun) assertStopped(target string) {
	r.t.Helper()
	pid := r.pluginPID(target)
	deadline := time.Now().Add(5 * time.Second)
	for {
		alive, err := processAlive(pid)
		if err != nil {
			r.t.Skipf("cannot check process %d: %v", pid, err)
		}
		if !alive {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("plugin process %d for %s is still running after its timeout", pid, target)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// resultsFile reports whether the target wrote a results file.
func (r *processRun) resultsFile(target string) bool {
	r.t.Helper()
	_, err := os.Stat(filepath.Join(r.results, target, target+".json"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		r.t.Fatal(err)
	}
	return err == nil
}

// timedRun runs r and returns its exit code and how long it took.
func timedRun(r *processRun) (int, time.Duration) {
	start := time.Now()
	code := r.run()
	return code, time.Since(start)
}

func vars(kv ...string) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// TestRun_PluginProcessTimeout runs real plugin processes with a timeout set
// the way pvtr sets it, from the --timeout flag, and checks a plugin that
// runs past it is stopped: the run returns soon after the timeout, exits
// InternalError, the process is gone, no results are written and the log
// says why.
func TestRun_PluginProcessTimeout(t *testing.T) {
	r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome("hang")})
	viper.Set("timeout", "1s")
	code, took := timedRun(r)
	if code != InternalError {
		t.Fatalf("exit = %d, want InternalError (%d); log:\n%s", code, InternalError, r.log.String())
	}
	if took > 15*time.Second {
		t.Errorf("the run took %s; a 1s timeout should end it within seconds", took)
	}
	if !strings.Contains(r.log.String(), "plugin for svc did not finish within 1s, so pvtr stopped it") {
		t.Errorf("log does not say the plugin was stopped:\n%s", r.log.String())
	}
	if r.resultsFile("svc") {
		t.Errorf("a stopped plugin wrote results")
	}
	pkg := r.pkgs[0]
	if pkg.Successful || pkg.Error == nil || !strings.Contains(pkg.Error.Error(), "did not finish within 1s") {
		t.Errorf("Successful = %v, Error = %v", pkg.Successful, pkg.Error)
	}
	r.assertStopped("svc")
}

func TestRun_PluginProcessWithinTimeout(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome map[string]any
		timeout string
		code    int
		result  string
	}{
		{"passing well within", outcome("pass"), "30s", TestPass, "Passed"},
		{"failing well within", outcome("fail"), "30s", TestFail, "Failed"},
		{"slow but within", vars("outcome", "slow", "sleep", "300ms"), "20s", TestPass, "Passed"},
		{"no limit", vars("outcome", "slow", "sleep", "300ms"), "0", TestPass, "Passed"},
		{"no timeout set", outcome("pass"), "", TestPass, "Passed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: tc.outcome})
			viper.Set("timeout", tc.timeout)
			if code := r.run(); code != tc.code {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, tc.code, r.log.String())
			}
			if got := r.result("svc"); got != tc.result {
				t.Errorf("PROC.C01.TR01 = %q, want %q", got, tc.result)
			}
			if strings.Contains(r.log.String(), "did not finish") {
				t.Errorf("a plugin within its timeout was reported stopped:\n%s", r.log.String())
			}
		})
	}
}

// A plugin stopped for its timeout fails only its own target: the others in
// the run still run and write results, one at a time or in parallel.
func TestRun_PluginProcessTimeoutStopsOnlyItsTarget(t *testing.T) {
	for _, concurrency := range []int{1, 2} {
		t.Run("concurrency "+strconv.Itoa(concurrency), func(t *testing.T) {
			r := newProcessRun(t,
				processTarget{name: "hung", mode: processPlugin, vars: outcome("hang")},
				processTarget{name: "fine", mode: processPlugin, vars: outcome("pass")},
			)
			viper.Set("timeout", "1s")
			viper.Set("concurrency", concurrency)
			code, took := timedRun(r)
			if code != InternalError {
				t.Fatalf("exit = %d, want InternalError (%d); log:\n%s", code, InternalError, r.log.String())
			}
			if took > 20*time.Second {
				t.Errorf("the run took %s", took)
			}
			if got := r.result("fine"); got != "Passed" {
				t.Errorf("fine = %q, want Passed: a timeout elsewhere must not stop it", got)
			}
			if r.resultsFile("hung") {
				t.Errorf("the stopped plugin wrote results")
			}
			r.assertStopped("hung")
		})
	}
}

// A target's own timeout wins over the top-level one, either way.
func TestRun_PluginProcessTargetTimeout(t *testing.T) {
	t.Run("a target lifts the top-level limit", func(t *testing.T) {
		r := newProcessRun(t,
			processTarget{name: "slow", mode: processPlugin, vars: vars("outcome", "slow", "sleep", "1500ms")},
		)
		viper.Set("timeout", "500ms")
		viper.Set("targets.slow.timeout", "0")
		if code := r.run(); code != TestPass {
			t.Fatalf("exit = %d, want TestPass: the target's timeout 0 lifts the limit; log:\n%s", code, r.log.String())
		}
	})
	t.Run("a target sets a tighter limit", func(t *testing.T) {
		r := newProcessRun(t,
			processTarget{name: "hung", mode: processPlugin, vars: outcome("hang")},
			processTarget{name: "fine", mode: processPlugin, vars: outcome("pass")},
		)
		viper.Set("targets.hung.timeout", "1s")
		code, took := timedRun(r)
		if code != InternalError || took > 20*time.Second {
			t.Fatalf("exit = %d after %s, want InternalError soon after 1s; log:\n%s", code, took, r.log.String())
		}
		if got := r.result("fine"); got != "Passed" {
			t.Errorf("fine = %q, want Passed", got)
		}
		r.assertStopped("hung")
	})
}

// A malformed timeout stops the run before any plugin starts, naming every
// bad target at once.
func TestRun_PluginProcessBadTimeout(t *testing.T) {
	r := newProcessRun(t,
		processTarget{name: "a", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "b", mode: processPlugin, vars: outcome("pass")},
	)
	viper.Set("targets.a.timeout", "30")
	viper.Set("targets.b.timeout", "-1m")
	if code := r.run(); code != BadUsage {
		t.Fatalf("exit = %d, want BadUsage (%d); log:\n%s", code, BadUsage, r.log.String())
	}
	for _, target := range []string{"a", "b"} {
		if r.ranPlugin(target) {
			t.Errorf("plugin for %s started despite a bad timeout", target)
		}
	}
	log := r.log.String()
	for _, want := range []string{"bad timeout", "target a: targets.a.timeout is \"30\", not a duration", "target b: targets.b.timeout is \"-1m\"; it must not be negative"} {
		if !strings.Contains(log, want) {
			t.Errorf("log is missing %q:\n%s", want, log)
		}
	}
}

// setConfigTimeouts adds timeouts to the config file newProcessRun wrote and
// reads it the way pvtr does, with ReadConfig, so the timeouts come from the
// file and the environment rather than from viper.Set.
func (r *processRun) setConfigTimeouts(top string, perTarget map[string]string) {
	r.t.Helper()
	path := viper.GetString("config")
	data, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		r.t.Fatal(err)
	}
	if top != "" {
		cfg["timeout"] = top
	}
	targets := cfg["targets"].(map[string]any)
	for name, timeout := range perTarget {
		targets[name].(map[string]any)["timeout"] = timeout
	}
	if data, err = json.Marshal(cfg); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		r.t.Fatal(err)
	}
	ReadConfig()
}

// Timeouts read from the config file, as pvtr run reads them.
func TestRun_PluginProcessTimeoutFromConfigFile(t *testing.T) {
	r := newProcessRun(t,
		processTarget{name: "hung", mode: processPlugin, vars: outcome("hang")},
		processTarget{name: "slow", mode: processPlugin, vars: vars("outcome", "slow", "sleep", "1500ms")},
	)
	r.setConfigTimeouts("1s", map[string]string{"slow": "30s"})
	code, took := timedRun(r)
	if code != InternalError || took > 20*time.Second {
		t.Fatalf("exit = %d after %s; log:\n%s", code, took, r.log.String())
	}
	if got := r.result("slow"); got != "Passed" {
		t.Errorf("slow = %q, want Passed: its own 30s wins over the file's 1s", got)
	}
	if !strings.Contains(r.log.String(), "plugin for hung did not finish within 1s") {
		t.Errorf("log:\n%s", r.log.String())
	}
	r.assertStopped("hung")
}

// PVTR_TIMEOUT sets the top-level timeout, under a target's own.
func TestRun_PluginProcessTimeoutFromEnvironment(t *testing.T) {
	t.Setenv("PVTR_TIMEOUT", "1s")
	r := newProcessRun(t, processTarget{name: "hung", mode: processPlugin, vars: outcome("hang")})
	r.setConfigTimeouts("", nil)
	code, took := timedRun(r)
	if code != InternalError || took > 15*time.Second {
		t.Fatalf("exit = %d after %s; log:\n%s", code, took, r.log.String())
	}
	if !strings.Contains(r.log.String(), "did not finish within 1s") {
		t.Errorf("log:\n%s", r.log.String())
	}
}

// Plugins stopped in parallel are stopped together: three hung plugins with
// a 1s timeout end the run in about one timeout, not three.
func TestRun_PluginProcessParallelTimeouts(t *testing.T) {
	r := newProcessRun(t,
		processTarget{name: "a", mode: processPlugin, vars: outcome("hang")},
		processTarget{name: "b", mode: processPlugin, vars: outcome("hang")},
		processTarget{name: "c", mode: processPlugin, vars: outcome("hang")},
	)
	viper.Set("timeout", "1s")
	viper.Set("concurrency", 3)
	code, took := timedRun(r)
	if code != InternalError {
		t.Fatalf("exit = %d; log:\n%s", code, r.log.String())
	}
	if took > 12*time.Second {
		t.Errorf("three parallel 1s timeouts took %s", took)
	}
	for _, target := range []string{"a", "b", "c"} {
		if !strings.Contains(r.log.String(), "plugin for "+target+" did not finish within 1s") {
			t.Errorf("no timeout logged for %s:\n%s", target, r.log.String())
		}
		r.assertStopped(target)
	}
}
