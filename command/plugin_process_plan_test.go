package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// planProcess runs this test binary as the process plugin with the plan
// subcommand for target svc, configured with applicability and vars, and
// returns its stdout, stderr and exit code.
func planProcess(t *testing.T, applicability string, vars map[string]any, args ...string) (stdout, stderr string, code int, writeDir string) {
	t.Helper()
	dir := t.TempDir()
	writeDir = filepath.Join(dir, "results")
	cfg := map[string]any{
		"write-directory": writeDir,
		"targets": map[string]any{"svc": map[string]any{
			"plugin": "test/" + processPlugin,
			"policy": map[string]any{"catalogs": []string{processCatalog}, "applicability": []string{applicability}},
			"vars":   vars,
		}},
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, append([]string{PlanCommand, "--config", cfgPath, "--service", "svc"}, args...)...)
	cmd.Env = append(os.Environ(), pluginProcessEnv+"="+processPlugin, "PVTR_BINARIES_PATH="+filepath.Join(dir, "bin"))
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err = cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case errors.As(err, &exitErr):
		code = exitErr.ExitCode()
	case err != nil:
		t.Fatalf("running the plugin: %v", err)
	}
	return out.String(), errOut.String(), code, writeDir
}

// A real plugin process plans its run without running its loader or step:
// the vars make the loader fail and the step panic if either runs.
func TestPluginProcessPlan(t *testing.T) {
	stdout, stderr, code, writeDir := planProcess(t, "default", map[string]any{"outcome": "panic", "loader": "fail"}, "--json")
	if code != 0 {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	var p pluginkit.Plan
	if err := json.Unmarshal([]byte(stdout), &p); err != nil {
		t.Fatalf("stdout is not a plan: %v\n%s", err, stdout)
	}
	if p.Plugin != "process-plugin" || p.Target != "svc" || len(p.Catalogs) != 1 {
		t.Fatalf("plan = %+v", p)
	}
	req := p.Catalogs[0].Requirements[0]
	if req.Requirement != "PROC.C01.TR01" || req.Status != pluginkit.PlanRuns || len(req.Steps) != 1 || !strings.Contains(req.Steps[0], "outcomeStep") {
		t.Errorf("requirement = %+v", req)
	}
	if strings.Contains(stderr, "panicked") || strings.Contains(stderr, "test loader failed") {
		t.Errorf("the plugin ran its loader or step:\n%s", stderr)
	}
	if _, err := os.Stat(writeDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("planning wrote into the write directory: %v", err)
	}
}

func TestPluginProcessPlan_Text(t *testing.T) {
	stdout, stderr, code, _ := planProcess(t, "default", map[string]any{"outcome": "pass"})
	if code != 0 || !strings.Contains(stdout, "process-catalog: 1 runs, 0 not applicable, 0 no steps, 0 invalid") {
		t.Errorf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
}

// A plan of a run that would stop exits non-zero, with the plan saying why.
func TestPluginProcessPlan_RunWouldStop(t *testing.T) {
	stdout, _, code, _ := planProcess(t, "maturity-9", map[string]any{"outcome": "pass"}, "--json")
	if code == 0 {
		t.Fatalf("exit 0 for a run that would stop\n%s", stdout)
	}
	var p pluginkit.Plan
	if err := json.Unmarshal([]byte(stdout), &p); err != nil {
		t.Fatalf("stdout is not a plan: %v\n%s", err, stdout)
	}
	if !strings.Contains(p.Error, "maturity-9") || p.Catalogs[0].Requirements[0].Status != pluginkit.PlanNotApplicable {
		t.Errorf("plan = %+v", p)
	}
}
