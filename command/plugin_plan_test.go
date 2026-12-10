package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// planCLI builds the plugin commands for an orchestrator over the process
// test catalog, whose step and loader fail the test if run, and a config
// file holding doc for target svc. It returns the command and the write
// directory the config names.
func planCLI(t *testing.T, doc string) (cmdOut *bytes.Buffer, run func(args ...string) error, writeDir string) {
	t.Helper()
	resetViper()
	t.Cleanup(resetViper)
	dir := t.TempDir()
	writeDir = filepath.Join(dir, "results")
	cfgPath := filepath.Join(dir, "config.yml")
	if err := os.WriteFile(cfgPath, []byte(doc+"\nwrite-directory: "+writeDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "plan-plugin", PluginVersion: "2.0.0"}
	orchestrator.AddLoader(func(*config.Config) (any, error) {
		t.Error("plan ran the loader")
		return nil, errors.New("no")
	})
	if err := orchestrator.AddReferenceCatalogs("catalogs", os.DirFS(filepath.Join("testdata", "plugin-process"))); err != nil {
		t.Fatal(err)
	}
	step := gemara.NamedStep("outcome", func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		t.Error("plan ran a step")
		return gemara.Failed, "", gemara.Undetermined
	})
	if err := orchestrator.AddEvaluationSuite(processCatalog, nil, map[string][]gemara.AssessmentStep{"PROC.C01.TR01": {step}}); err != nil {
		t.Fatal(err)
	}
	// Building the plugin commands binds their --target and --service flags
	// into config, which viper.Reset does not clear; unbind them so a
	// --service passed here does not leak into later tests.
	t.Cleanup(func() {
		ActiveEvaluationOrchestrator = nil
		config.BindTargetFlags(nil)
	})

	out := &bytes.Buffer{}
	return out, func(args ...string) error {
		cmd := NewPluginCommands("plan-plugin", "2.0.0", "abc", "now", orchestrator)
		cmd.SetOut(out)
		cmd.SetErr(out)
		cmd.SetArgs(append(append([]string{}, args...), "--config", cfgPath, "--service", "svc"))
		return cmd.Execute()
	}, writeDir
}

const planConfig = `
targets:
  svc:
    plugin: test/plan
    policy:
      catalogs: [process-catalog]
      applicability: [%s]
`

func TestPlanCommand_Text(t *testing.T) {
	out, run, writeDir := planCLI(t, strings.Replace(planConfig, "%s", "default", 1))
	if err := run("plan"); err != nil {
		t.Fatalf("plan: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"Plan for svc with plan-plugin 2.0.0\n",
		"Applicability: default\n",
		"process-catalog: 1 runs, 0 not applicable, 0 no steps, 0 invalid\n",
		"  runs  PROC.C01  PROC.C01.TR01  outcome\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
	if _, err := os.Stat(writeDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("plan wrote into the write directory: %v", err)
	}
}

func TestPlanCommand_JSON(t *testing.T) {
	out, run, _ := planCLI(t, strings.Replace(planConfig, "%s", "default, other", 1))
	if err := run("plan", "--json"); err != nil {
		t.Fatalf("plan --json: %v\n%s", err, out.String())
	}
	var p pluginkit.Plan
	if err := json.Unmarshal(out.Bytes(), &p); err != nil {
		t.Fatalf("output is not a plan: %v\n%s", err, out.String())
	}
	if p.Target != "svc" || len(p.Catalogs) != 1 || p.Catalogs[0].Requirements[0].Status != pluginkit.PlanRuns {
		t.Errorf("plan = %+v", p)
	}
}

// A plan of a run that would stop prints the plan, with the reason, and
// fails without printing the error again.
func TestPlanCommand_RunWouldStop(t *testing.T) {
	out, run, _ := planCLI(t, strings.Replace(planConfig, "%s", "maturity-9", 1))
	err := run("plan")
	if !errors.Is(err, errRunWouldStop) {
		t.Fatalf("err = %v, want errRunWouldStop", err)
	}
	if !strings.Contains(out.String(), "not applicable  PROC.C01  PROC.C01.TR01  applies to default; the run requests maturity-9") ||
		!strings.Contains(out.String(), "The run would stop before evaluating anything: ") {
		t.Errorf("output:\n%s", out.String())
	}
	if strings.Contains(out.String(), "Error:") || strings.Contains(out.String(), "Usage:") {
		t.Errorf("the error or usage was printed too:\n%s", out.String())
	}
}

func TestPlanCommand_RunWouldStopJSON(t *testing.T) {
	out, run, _ := planCLI(t, strings.Replace(planConfig, "%s", "maturity-9", 1))
	if err := run("plan", "--json"); !errors.Is(err, errRunWouldStop) {
		t.Fatalf("err = %v", err)
	}
	var p pluginkit.Plan
	if err := json.Unmarshal(out.Bytes(), &p); err != nil {
		t.Fatalf("output is not only JSON: %v\n%s", err, out.String())
	}
	if !strings.Contains(p.Error, "maturity-9") {
		t.Errorf("plan error = %q", p.Error)
	}
}

func TestPlanCommand_NoOrchestrator(t *testing.T) {
	ActiveEvaluationOrchestrator = nil
	cmd := planCommand()
	cmd.SetArgs(nil)
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "no active evaluation orchestrator") {
		t.Errorf("err = %v", err)
	}
}

func TestPlanCommand_IsRegistered(t *testing.T) {
	cmd := NewPluginCommands("p", "1", "c", "t", &pluginkit.EvaluationOrchestrator{})
	// Building the plugin commands binds their --target and --service flags
	// into config, which viper.Reset does not clear; unbind them so a
	// --service passed here does not leak into later tests.
	t.Cleanup(func() {
		ActiveEvaluationOrchestrator = nil
		config.BindTargetFlags(nil)
	})
	plan, _, err := cmd.Find([]string{PlanCommand})
	if err != nil || plan.Name() != PlanCommand || plan.Flags().Lookup("json") == nil {
		t.Errorf("plan subcommand = %v, %v", plan, err)
	}
}
