package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// planProcessRun sets up targets as newProcessRun does, and makes the plugin
// processes planOne starts serve the given mode.
func planProcessRun(t *testing.T, mode string, targets ...processTarget) *processRun {
	t.Helper()
	r := newProcessRun(t, targets...)
	t.Setenv(pluginProcessEnv, mode)
	return r
}

// setFileApplicability rewrites the target's applicability in the config
// file newProcessRun wrote, which is what the plugin process reads.
func setFileApplicability(t *testing.T, target string, values ...string) {
	t.Helper()
	path := viper.GetString("config")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["targets"].(map[string]any)[target].(map[string]any)["policy"].(map[string]any)["applicability"] = values
	if data, err = json.Marshal(cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPlanOne(t *testing.T) {
	r := planProcessRun(t, processPlugin, processTarget{name: "svc", mode: processPlugin, vars: outcome("panic")})
	tp := planOne(r.pkgs[0])
	if tp.Error != "" || tp.Plan == nil {
		t.Fatalf("target plan = %+v", tp)
	}
	if tp.Target != "svc" || tp.Plugin != "test/"+processPlugin || tp.Plan.Target != "svc" {
		t.Errorf("target plan = %+v", tp)
	}
	if got := tp.Plan.Catalogs[0].Requirements[0]; got.Status != pluginkit.PlanRuns {
		t.Errorf("requirement = %+v", got)
	}
	if strings.Contains(r.log.String(), "panicked") {
		t.Errorf("a step ran:\n%s", r.log.String())
	}
}

// A run that would stop still has a plan; the plugin's non-zero exit is
// not an error here.
func TestPlanOne_RunWouldStop(t *testing.T) {
	r := planProcessRun(t, processPlugin, processTarget{name: "svc", mode: processPlugin, vars: outcome("pass")})
	setFileApplicability(t, "svc", "maturity-9")
	tp := planOne(r.pkgs[0])
	if tp.Error != "" || tp.Plan == nil || !strings.Contains(tp.Plan.Error, "maturity-9") {
		t.Errorf("target plan = %+v", tp)
	}
}

func TestPlanOne_PluginPrintsNoPlan(t *testing.T) {
	r := planProcessRun(t, crashPlugin, processTarget{name: "svc", mode: crashPlugin})
	tp := planOne(r.pkgs[0])
	if tp.Plan != nil || !strings.Contains(tp.Error, "its plugin failed") || !strings.Contains(tp.Error, "crash plugin exiting before the handshake") {
		t.Errorf("target plan = %+v", tp)
	}
}

func TestPlanOne_MissingBinary(t *testing.T) {
	r := planProcessRun(t, processPlugin, processTarget{name: "svc", mode: processPlugin})
	r.pkgs[0].Path = "/nonexistent/plugin"
	tp := planOne(r.pkgs[0])
	if tp.Plan != nil || tp.Error == "" {
		t.Errorf("target plan = %+v", tp)
	}
}

func TestRunWithin(t *testing.T) {
	t.Run("finishes", func(t *testing.T) {
		err := runWithin(func() error { return nil }, func() error { return errors.New("exit 1") }, func() { t.Error("killed") }, time.Second)
		if err == nil || err.Error() != "exit 1" {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("does not start", func(t *testing.T) {
		err := runWithin(func() error { return errors.New("no such file") }, func() error { t.Error("waited"); return nil }, func() {}, time.Second)
		if err == nil || err.Error() != "no such file" {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("runs too long", func(t *testing.T) {
		release := make(chan struct{})
		killed := false
		err := runWithin(func() error { return nil }, func() error { <-release; return errors.New("killed") }, func() { killed = true; close(release) }, 20*time.Millisecond)
		if !killed || err == nil || !strings.Contains(err.Error(), "did not finish within 20ms") {
			t.Errorf("killed %v, err %v", killed, err)
		}
	})
}

func TestPlanFailure(t *testing.T) {
	for _, tc := range []struct {
		err    error
		stderr string
		want   string
	}{
		{nil, "", "it printed no plan"},
		{errors.New("exit status 1"), "", "its plugin failed: exit status 1"},
		{errors.New("exit status 4"), "\nline one\n\nline two\nline three\nline four\n", "its plugin failed: exit status 4: line two; line three; line four"},
	} {
		if got := planFailure(tc.err, tc.stderr); got != tc.want {
			t.Errorf("planFailure = %q, want %q", got, tc.want)
		}
	}
}

// A plugin built before plan existed rejects the subcommand; the target plan
// says so plainly.
func TestPlanOne_PluginWithoutPlan(t *testing.T) {
	r := planProcessRun(t, oldPlugin, processTarget{name: "svc", mode: oldPlugin})
	tp := planOne(r.pkgs[0])
	if tp.Plan != nil || !strings.Contains(tp.Error, "its plugin has no plan subcommand") {
		t.Errorf("target plan = %+v", tp)
	}
}

func TestPlanTargets(t *testing.T) {
	r := planProcessRun(t, processPlugin,
		processTarget{name: "first", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "second", mode: processPlugin, vars: outcome("fail")},
	)
	plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
	if code != TestPass || len(plans) != 2 {
		t.Fatalf("exit %d, %d plans: %+v", code, len(plans), plans)
	}
	if plans[0].Target != "first" || plans[1].Target != "second" || plans[0].Plan == nil || plans[1].Plan == nil {
		t.Errorf("plans = %+v", plans)
	}
}

func TestPlanTargets_OneTarget(t *testing.T) {
	r := planProcessRun(t, processPlugin,
		processTarget{name: "first", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "second", mode: processPlugin, vars: outcome("pass")},
	)
	viper.Set("target", "SECOND")
	plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
	if code != TestPass || len(plans) != 1 || plans[0].Target != "second" {
		t.Errorf("exit %d, plans %+v", code, plans)
	}
}

func TestPlanTargets_StopsAsRunStops(t *testing.T) {
	t.Run("an unknown target", func(t *testing.T) {
		r := planProcessRun(t, processPlugin, processTarget{name: "first", mode: processPlugin})
		viper.Set("target", "nope")
		plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
		if code != BadUsage || plans != nil || !strings.Contains(r.log.String(), `target "nope" is not defined`) {
			t.Errorf("exit %d, plans %v, log:\n%s", code, plans, r.log.String())
		}
	})
	t.Run("a plugin not installed", func(t *testing.T) {
		r := planProcessRun(t, processPlugin, processTarget{name: "first", mode: processPlugin})
		r.pkgs[0].Installed = false
		plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
		if code != BadUsage || plans != nil || !strings.Contains(r.log.String(), "not installed") {
			t.Errorf("exit %d, plans %v, log:\n%s", code, plans, r.log.String())
		}
	})
	t.Run("nothing requested", func(t *testing.T) {
		r := planProcessRun(t, processPlugin)
		if plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return nil }); code != NoTests || plans != nil {
			t.Errorf("exit %d, plans %v", code, plans)
		}
	})
}

// A target whose run would stop, or whose plugin gives no plan, makes the
// exit BadUsage; the other targets are still planned.
func TestPlanTargets_ExitCode(t *testing.T) {
	r := planProcessRun(t, processPlugin,
		processTarget{name: "fine", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "stops", mode: processPlugin, vars: outcome("pass")},
	)
	setFileApplicability(t, "stops", "maturity-9")
	plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
	if code != BadUsage || len(plans) != 2 || plans[0].Plan.Error != "" || plans[1].Plan.Error == "" {
		t.Errorf("exit %d, plans %+v", code, plans)
	}
}

// hclogFor returns a logger writing to the run's log.
func hclogFor(r *processRun) hclog.Logger {
	return hclog.New(&hclog.LoggerOptions{Output: &r.log, Level: hclog.Error})
}

// With concurrency, targets are planned at once and still come back in
// config order.
func TestPlanTargets_Concurrency(t *testing.T) {
	r := planProcessRun(t, processPlugin,
		processTarget{name: "a", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "b", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "c", mode: processPlugin, vars: outcome("pass")},
	)
	viper.Set("concurrency", 3)
	plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
	if code != TestPass || len(plans) != 3 {
		t.Fatalf("exit %d, plans %+v", code, plans)
	}
	for i, want := range []string{"a", "b", "c"} {
		if plans[i].Target != want || plans[i].Plan == nil {
			t.Errorf("plan %d = %+v, want target %s", i, plans[i], want)
		}
	}
}

func TestPlanTargets_BadConcurrency(t *testing.T) {
	r := planProcessRun(t, processPlugin, processTarget{name: "a", mode: processPlugin, vars: outcome("pass")})
	viper.Set("concurrency", "many")
	if plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs }); code != BadUsage || plans != nil {
		t.Errorf("exit %d, plans %v", code, plans)
	}
	if !strings.Contains(r.log.String(), `concurrency must be a non-negative integer, got "many"`) {
		t.Errorf("log:\n%s", r.log.String())
	}
}

// End to end in this package: real plugin processes for two targets, one
// whose run would stop, planned and written as text.
func TestPlanTargets_EndToEndText(t *testing.T) {
	r := planProcessRun(t, processPlugin,
		processTarget{name: "fine", mode: processPlugin, vars: outcome("pass")},
		processTarget{name: "stops", mode: processPlugin, vars: outcome("pass")},
	)
	setFileApplicability(t, "stops", "maturity-9")
	plans, code := PlanTargets(hclogFor(r), func() []*PluginPkg { return r.pkgs })
	if code != BadUsage {
		t.Errorf("exit %d, want BadUsage", code)
	}
	var buf bytes.Buffer
	if err := WriteTargetPlansText(&buf, plans); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Plan for fine with process-plugin 1.0.0\n",
		"  runs  PROC.C01  PROC.C01.TR01  github.com/privateerproj/privateer-sdk/command.outcomeStep\n",
		"Plan for stops with process-plugin 1.0.0\n",
		"Applicability: maturity-9 (no requirement uses maturity-9)\n",
		"  not applicable  PROC.C01  PROC.C01.TR01  applies to default; the run requests maturity-9\n",
		"The run would stop before evaluating anything: ",
		"\n2 targets: 1 runs, 1 not applicable, 0 no steps, 0 invalid\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output is missing %q:\n%s", want, out)
		}
	}
}
