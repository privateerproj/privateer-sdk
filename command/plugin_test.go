package command

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/spf13/viper"
)

var (
	pluginName         = "test"
	buildVersion       = "1.0.0"
	buildGitCommitHash = "123"
	buildTime          = "2020-01-01T00:00:00Z"
)

func TestNewPluginCommands(t *testing.T) {
	orchestrator := &pluginkit.EvaluationOrchestrator{
		PluginName: pluginName,
	}
	cmd := NewPluginCommands(pluginName, buildVersion, buildGitCommitHash, buildTime, orchestrator)
	if cmd.Use != pluginName {
		t.Errorf("Expected cmd.Use to be %s, but got %s", pluginName, cmd.Use)
	}
	if cmd.Short != "Test suite for test." {
		t.Errorf("Expected cmd.Short to be 'Test suite for test.', but got %s", cmd.Short)
	}
	if cmd.PersistentPreRun == nil {
		t.Error("Expected cmd.PersistentPreRun to be set")
	}
	if cmd.Run == nil {
		t.Error("Expected cmd.Run to be set")
	}
}

func TestRunCommand(t *testing.T) {
	runCmd := runCommand(pluginName)
	if runCmd.Use != pluginName {
		t.Errorf("Expected runCmd.Use to be %s, but got %s", pluginName, runCmd.Use)
	}
	if runCmd.Short != "Test suite for test." {
		t.Errorf("Expected runCmd.Short to be 'Test suite for test.', but got %s", runCmd.Short)
	}
	if runCmd.PersistentPreRun == nil {
		t.Error("Expected runCmd.PersistentPreRun to be set")
	}
	if runCmd.Run == nil {
		t.Error("Expected runCmd.Run to be set")
	}
}

func TestDebugCommand(t *testing.T) {
	cmd := debugCommand()
	if cmd.Use != "debug" {
		t.Errorf("Expected cmd.Use to be 'debug', but got %s", cmd.Use)
	}
	if cmd.Short != "Run the Plugin in debug mode" {
		t.Errorf("Expected cmd.Short to be 'Run the Plugin in debug mode', but got %s", cmd.Short)
	}
	if cmd.Run == nil {
		t.Error("Expected cmd.Run to be set")
	}
}

func TestPublishManifestCommand(t *testing.T) {
	cmd := publishManifestCommand()
	if cmd.Use != pluginkit.PublishManifestCommand {
		t.Errorf("Expected cmd.Use to be %q, but got %s", pluginkit.PublishManifestCommand, cmd.Use)
	}
	if cmd.RunE == nil {
		t.Fatal("Expected cmd.RunE to be set")
	}

	// The command surfaces PublishManifest's fail-closed errors (here: a plugin
	// that declares no Publisher). The manifest-derivation + JSON shape itself is
	// covered by pluginkit's TestPublishManifest_*; this asserts the wiring.
	ActiveEvaluationOrchestrator = &pluginkit.EvaluationOrchestrator{}
	t.Cleanup(func() { ActiveEvaluationOrchestrator = nil })
	if err := cmd.RunE(cmd, nil); err == nil || !strings.Contains(err.Error(), "Publisher") {
		t.Fatalf("expected the command to surface the no-Publisher error, got %v", err)
	}
}

// --catalogs-only skips the publish checks, so a plugin with no Publisher or
// License still reports the catalogs `pvtr install --local` must cache.
func TestPublishManifestCommand_CatalogsOnly(t *testing.T) {
	o := &pluginkit.EvaluationOrchestrator{}
	if err := o.AddCatalogs("openssf/osps-baseline@v2026.08.26"); err != nil {
		t.Fatal(err)
	}
	ActiveEvaluationOrchestrator = o
	t.Cleanup(func() { ActiveEvaluationOrchestrator = nil })

	cmd := publishManifestCommand()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--" + pluginkit.CatalogsOnlyFlag})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("got %v, want nil", err)
	}
	var m pluginkit.PublishManifest
	if err := json.Unmarshal(out.Bytes(), &m); err != nil {
		t.Fatalf("decoding %q: %v", out.String(), err)
	}
	if len(m.Catalogs) != 1 || m.Catalogs[0] != "openssf/osps-baseline@v2026.08.26" {
		t.Fatalf("got catalogs %v", m.Catalogs)
	}
}

func TestPublishManifestCommand_SilencesUsageOnError(t *testing.T) {
	ActiveEvaluationOrchestrator = &pluginkit.EvaluationOrchestrator{}
	t.Cleanup(func() { ActiveEvaluationOrchestrator = nil })

	cmd := publishManifestCommand()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "Publisher") {
		t.Fatalf("expected the command to surface the no-Publisher error, got %v", err)
	}
	if strings.Contains(stdout.String(), "Usage:") || strings.Contains(stderr.String(), "Usage:") {
		t.Fatalf("expected no Cobra usage text on error, got stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "Publisher") {
		t.Fatalf("expected concise error message on stderr, got %q", stderr.String())
	}
}

func TestVersionCommand(t *testing.T) {
	cmd := versionCommand(buildVersion, buildGitCommitHash, buildTime)
	if cmd.Use != "version" {
		t.Errorf("Expected cmd.Use to be 'version', but got %s", cmd.Use)
	}
	if cmd.Short != "Display version details." {
		t.Errorf("Expected cmd.Short to be 'Display version details.', but got %s", cmd.Short)
	}
	if cmd.RunE == nil {
		t.Error("Expected cmd.RunE to be set")
	}
}

type versionFailWriter struct{}

func (versionFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestVersionCommand_ReturnsOutputErrors(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "plain", args: []string{}},
		{name: "verbose", args: []string{"--verbose"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			cmd := versionCommand(buildVersion, buildGitCommitHash, buildTime)
			var stderr bytes.Buffer
			cmd.SetOut(versionFailWriter{})
			cmd.SetErr(&stderr)
			cmd.SetArgs(tc.args)

			err := cmd.Execute()
			if !errors.Is(err, io.ErrClosedPipe) {
				t.Fatalf("expected output error, got %v", err)
			}
			if !strings.Contains(err.Error(), "writing version output") {
				t.Errorf("missing error context: %v", err)
			}
			if strings.Contains(stderr.String(), "Usage:") {
				t.Errorf("output failure printed usage: %q", stderr.String())
			}
		})
	}
}

func TestVersionCommandVerboseFlag(t *testing.T) {
	defer viper.Reset()
	cmd := versionCommand(buildVersion, buildGitCommitHash, buildTime)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"-v"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("version -v returned an error: %v", err)
	}
	for _, want := range []string{"Commit:", buildGitCommitHash, "Build Time:", buildTime} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("verbose output %q does not contain %q", out.String(), want)
		}
	}
}
