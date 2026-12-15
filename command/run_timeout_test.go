package command

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

func TestSetTimeouts(t *testing.T) {
	resetViper()
	t.Cleanup(resetViper)
	viper.Set("timeout", "10m")
	viper.Set("targets.slow.timeout", "1h")
	viper.Set("targets.open.timeout", "0")
	viper.Set("targets.plain.plugin", "p")
	pkgs := []*PluginPkg{{ServiceTarget: "slow"}, {ServiceTarget: "open"}, {ServiceTarget: "plain"}}
	if err := setTimeouts(pkgs); err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{time.Hour, 0, 10 * time.Minute} {
		if pkgs[i].Timeout != want {
			t.Errorf("%s timeout = %s, want %s", pkgs[i].ServiceTarget, pkgs[i].Timeout, want)
		}
	}

	viper.Set("targets.b.timeout", "soon")
	viper.Set("targets.a.timeout", 30)
	err := setTimeouts([]*PluginPkg{{ServiceTarget: "b"}, {ServiceTarget: "slow"}, {ServiceTarget: "a"}})
	if err == nil {
		t.Fatal("no error for two bad timeouts")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "bad timeout: target a: ") || !strings.Contains(msg, "; target b: ") {
		t.Errorf("err = %q, want both targets, sorted", msg)
	}
}

func TestSetRunFlags_Timeout(t *testing.T) {
	resetViper()
	t.Cleanup(resetViper)
	cmd := &cobra.Command{Use: "run", Run: func(*cobra.Command, []string) {}}
	SetRunFlags(cmd)
	flag := cmd.PersistentFlags().Lookup("timeout")
	if flag == nil || flag.DefValue != "" {
		t.Fatalf("--timeout flag = %+v, want one with no default", flag)
	}
	cmd.SetArgs([]string{"--timeout", "45s"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := viper.GetString("timeout"); got != "45s" {
		t.Errorf("viper timeout = %q, want the flag's 45s", got)
	}
}
