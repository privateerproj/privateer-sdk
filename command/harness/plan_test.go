package harness

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
)

// missingPlugins are installed, requested targets whose binaries do not
// exist, so each target's plugin gives no plan.
func missingPlugins(t *testing.T, targets ...string) func() []*PluginPkg {
	t.Helper()
	var pkgs []*PluginPkg
	for _, target := range targets {
		pkgs = append(pkgs, &PluginPkg{Name: "ns/" + target, Path: filepath.Join(t.TempDir(), "no-such-plugin"), ServiceTarget: target, Installed: true, Requested: true})
	}
	return func() []*PluginPkg { return pkgs }
}

func runPlanCmd(t *testing.T, getPlugins func() []*PluginPkg, args ...string) (stdout, text string, err error) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	var out, errOut bytes.Buffer
	var w benchBufWriter
	cmd := planCmd(func() Writer { return &w }, getPlugins)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(args)
	err = cmd.Execute()
	return out.String(), w.String(), err
}

func TestPlanCmd_PluginGivesNoPlan(t *testing.T) {
	_, text, err := runPlanCmd(t, missingPlugins(t, "a", "b"))
	if ExitCode(err) != command.BadUsage {
		t.Errorf("exit = %d (%v), want BadUsage", ExitCode(err), err)
	}
	for _, want := range []string{"a (ns/a): no plan: ", "\nb (ns/b): no plan: ", "\n2 targets: 0 runs, 0 not applicable, 0 no steps, 0 invalid\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("output is missing %q:\n%s", want, text)
		}
	}
}

func TestPlanCmd_JSON(t *testing.T) {
	stdout, text, err := runPlanCmd(t, missingPlugins(t, "a"), "--json")
	if ExitCode(err) != command.BadUsage {
		t.Errorf("exit = %d", ExitCode(err))
	}
	if text != "" {
		t.Errorf("--json also wrote text:\n%s", text)
	}
	var plans []command.TargetPlan
	if err := json.Unmarshal([]byte(stdout), &plans); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(plans) != 1 || plans[0].Target != "a" || plans[0].Error == "" {
		t.Errorf("plans = %+v", plans)
	}
}

func TestPlanCmd_Target(t *testing.T) {
	_, text, _ := runPlanCmd(t, missingPlugins(t, "a", "b"), "--target", "b")
	if strings.Contains(text, "a (ns/a)") || !strings.Contains(text, "b (ns/b)") || !strings.Contains(text, "1 target:") {
		t.Errorf("--target b planned:\n%s", text)
	}
}

func TestPlanCmd_UnknownTarget(t *testing.T) {
	_, text, err := runPlanCmd(t, missingPlugins(t, "a"), "--target", "nope")
	if ExitCode(err) != command.BadUsage || text != "" {
		t.Errorf("exit %d, output:\n%s", ExitCode(err), text)
	}
}

func TestPlanCmd_NothingToPlan(t *testing.T) {
	_, _, err := runPlanCmd(t, func() []*PluginPkg { return nil })
	if ExitCode(err) != command.NoTests || !strings.Contains(err.Error(), "no targets to plan") {
		t.Errorf("err = %v (exit %d)", err, ExitCode(err))
	}
}

func TestGetPlanCmd_Shape(t *testing.T) {
	cmd := GetPlanCmd(func() Writer { return &benchBufWriter{} })
	if cmd.Use != "plan" || cmd.Flags().Lookup("json") == nil || cmd.Flags().Lookup("target") == nil {
		t.Errorf("plan command = %+v", cmd)
	}
	if err := cmd.Args(cmd, []string{"extra"}); err == nil {
		t.Error("plan accepts arguments")
	}
}
