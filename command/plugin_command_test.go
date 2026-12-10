package command

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestPluginCommand(t *testing.T) {
	resetViper()
	t.Cleanup(resetViper)
	viper.Set("config", "/etc/pvtr.yml")
	viper.Set("loglevel", "debug")
	viper.Set("write-directory", "out")
	viper.Set("binaries-path", "/opt/bin")
	pkg := &PluginPkg{Path: "/opt/bin/plugin", ServiceTarget: "svc"}

	run := pkg.pluginCommand()
	if want := []string{"/opt/bin/plugin", "--config=/etc/pvtr.yml", "--loglevel=debug", "--service=svc"}; !slices.Equal(run.Args, want) {
		t.Errorf("args = %v, want %v", run.Args, want)
	}
	plan := pkg.pluginCommand(PlanCommand, "--json")
	if want := []string{"/opt/bin/plugin", "plan", "--json", "--config=/etc/pvtr.yml", "--loglevel=debug", "--service=svc"}; !slices.Equal(plan.Args, want) {
		t.Errorf("args = %v, want %v", plan.Args, want)
	}
	for _, want := range []string{"PVTR_BINARIES_PATH=/opt/bin", "PVTR_WRITE_DIRECTORY=out"} {
		if !slices.Contains(plan.Env, want) {
			t.Errorf("env is missing %s", want)
		}
	}

	// queueCmd keeps building the run command it always has.
	pkg.queueCmd()
	if strings.Join(pkg.Command.Args, " ") != strings.Join(run.Args, " ") || len(pkg.Command.Env) != len(run.Env) {
		t.Errorf("queueCmd = %v", pkg.Command.Args)
	}
}
