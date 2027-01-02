package config

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hashicorp/go-hclog"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// cleanupTmpDir removes a temp dir used by a test. On Windows, log files may
// still hold an open handle when the test ends (Windows forbids deleting open
// files), so a failed removal there is downgraded to a log line rather than a
// test failure. On other platforms cleanup is still strictly verified.
func cleanupTmpDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		if runtime.GOOS == "windows" {
			t.Logf("could not clean up tmpDir on Windows (open file handle): %v", err)
			return
		}
		t.Error("Failed to clean up tmpDir")
	}
}

// example config yaml objects

var testConfigs = []struct {
	testName             string
	runningServiceName   string
	runningApplicability []string
	requiredVars         []string
	missingVars          []string
	config               string
	output               string
	invasiveSet          bool
	writeDirSet          bool
	writeSet             bool
	expectedLogLevel     string
	expectedOutput       string
	expectedError        string
	expectedWrite        bool
}{
	{
		testName:             "Good - One Service",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:           "Good - Two Services",
		runningServiceName: "my-service-2",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
  my-service-2:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Log Level Set at Top Level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedLogLevel:     "debug",
		config: `
loglevel: debug
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Log Level Set in Service",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedLogLevel:     "debug",
		config: `
services:
  my-service-1:
    loglevel: debug
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Log Level Set in Service and Top Level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedLogLevel:     "debug",
		config: `
loglevel: info
services:
  my-service-1:
    loglevel: debug
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Invasive Set at Top Level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		invasiveSet:          true,
		config: `
invasive: true
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Invasive Set at Service Level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		invasiveSet:          true,
		config: `
services:
  my-service-1:
    invasive: true
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Invasive Set at Service and Top Level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		invasiveSet:          true,
		config: `
invasive: false
services:
  my-service-1:
    invasive: true
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Write Directory Set",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		writeDirSet:          true,
		config: `
write-directory: ./tmp
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - Required Var (Single)",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key"},
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
`}, {
		testName:             "Bad - Empty Required Var",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key"},
		missingVars:          []string{"key"},
		expectedError:        "missing required variables: [key]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: ""
`}, {
		testName:             "Bad - Whitespace-Only Required Var",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key"},
		missingVars:          []string{"key"},
		expectedError:        "missing required variables: [key]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: "   "
`}, {
		testName:             "Bad - Null Required Var",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key"},
		missingVars:          []string{"key"},
		expectedError:        "missing required variables: [key]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key:
`}, {
		testName:             "Good - Required Vars (Multiple)",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key", "key2"},
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
      key2: value2
`}, {
		testName:             "Bad - Missing Required Var (A)",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"missing"},
		missingVars:          []string{"missing"},
		expectedError:        "missing required variables: [missing]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
`}, {
		testName:             "Bad - Missing Required Var (B)",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key", "missing"},
		missingVars:          []string{"missing"},
		expectedError:        "missing required variables: [missing]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
`}, {
		testName:             "Bad - Missing Required Vars (A)",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"missing1", "missing2"},
		missingVars:          []string{"missing1", "missing2"},
		expectedError:        "missing required variables: [missing1 missing2]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
`}, {
		testName:             "Bad - Missing Required Vars (B)",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key", "missing1", "missing2"},
		missingVars:          []string{"missing1", "missing2"},
		expectedError:        "missing required variables: [missing1 missing2]",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
`}, {
		testName:             "Good - Policy at top level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		config: `
policy:
  catalogs:
    - FINOS-CCC
  applicability: ["tlp_green"]
services:
  my-service-1:
`},
	{
		testName:             "Bad - Missing Policy",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedError:        "invalid policy for service my-service-1. applicability=0 catalogs=0",
		config: `
services:
  my-service-1:
`}, {
		testName:             "Bad - Missing Applicability",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedError:        "invalid policy for service my-service-1. applicability=0 catalogs=1",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
`}, {
		testName:             "Good - Default YAML output when missing",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedOutput:       "yaml",
		config: `
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - designated output type JSON",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedOutput:       "json",
		config: `
output: json
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - designated output type YAML",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedOutput:       "yaml",
		config: `
output: yaml
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - designated output type JUnit, in any case",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedOutput:       "junit",
		config: `
output: JUnit
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - designated output type Markdown, in any case",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedOutput:       "markdown",
		config: `
output: Markdown
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Bad - Bad output type",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		expectedError:        "bad output type, allowed output types are json, yaml, sarif, gemara, junit, or markdown",
		config: `
output: bad
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - explicit write true",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		writeSet:             true,
		expectedWrite:        true,
		config: `
write: true
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - explicit write false",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		writeSet:             true,
		expectedWrite:        false,
		config: `
write: false
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - write non boolean default to false false",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{},
		writeSet:             true,
		expectedWrite:        false,
		config: `
write: blahblah
services:
  my-service-1:
    policy:
      catalogs: ["FINOS-CCC"]
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - required vars set at top level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key"},
		config: `
vars:
  key: value
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`}, {
		testName:             "Good - required vars set at top and service level",
		runningServiceName:   "my-service-1",
		runningApplicability: []string{"tlp_green"},
		requiredVars:         []string{"key", "key2"},
		config: `
vars:
  key: value
services:
  my-service-1:
    vars:
      key2: value2
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]`,
	},
}

func TestNewConfig(t *testing.T) {
	for _, tt := range testConfigs {
		t.Run(tt.testName, func(t *testing.T) {
			// setup viper with the test config
			viper.Reset()
			viper.SetConfigType("yaml")
			err := viper.ReadConfig(bytes.NewBufferString(tt.config))
			if err != nil {
				t.Fatalf("error reading config: %v", err)
			}

			viper.Set("service", tt.runningServiceName)
			c := NewConfig(tt.requiredVars)

			for _, foundApplicability := range tt.runningApplicability {
				var found bool
				for _, expectedApplicability := range c.Policy.Applicability {
					if foundApplicability == expectedApplicability {
						found = true
						break
					}
				}
				if !found && c.Error.Error() != tt.expectedError {
					t.Errorf("expected applicability to be '%v', got '%v'", tt.runningApplicability, c.Policy)
					break
				}
			}

			if c.Error == nil && tt.expectedError != "" {
				t.Errorf("expected error '%s', got nil", tt.expectedError)
				return
			} else if c.Error != nil && tt.expectedError == "" {
				t.Errorf("expected no error, got %v", c.Error)
				return
			} else if c.Error != nil && tt.expectedError != c.Error.Error() {
				t.Errorf("expected error '%s', got '%s'", tt.expectedError, c.Error.Error())
				return
			} else if c.Error != nil && tt.expectedError == c.Error.Error() {
				return
			}

			if c.ServiceName != tt.runningServiceName {
				t.Errorf("expected service name to be '%s', got '%s'", tt.runningServiceName, c.ServiceName)
			}

			if tt.invasiveSet != c.Invasive {
				t.Errorf("expected invasive to be '%v', but got '%v'", tt.invasiveSet, c.Invasive)
			}

			if tt.writeDirSet && c.WriteDirectory == "" {
				t.Errorf("expected write directory to be set")
			} else if !tt.writeDirSet && c.WriteDirectory != defaultWritePath() {
				t.Errorf("expected write directory to be default, but got '%s'", c.WriteDirectory)
			}

			if len(c.Policy.ControlCatalogs) == 0 {
				t.Errorf("expected policy to be set, but got %v", c.Policy)
			}

			if tt.expectedLogLevel != "" && c.LogLevel != tt.expectedLogLevel {
				t.Errorf("expected log level to be set to '%s', but got '%s'", tt.expectedLogLevel, c.LogLevel)
			}

			if tt.expectedOutput != "" && c.Output != tt.expectedOutput {
				t.Errorf("expected output to be '%s', but got '%s'", tt.expectedOutput, c.Output)
			}

			if tt.writeSet && tt.expectedWrite != c.Write {
				t.Errorf("expected write to be '%t', but got '%t'", tt.expectedWrite, c.Write)
			}
		})
	}
}

func TestNewConfig_InheritsTopLevelAISettingsIntoVars(t *testing.T) {
	viper.Reset()
	viper.SetConfigType("yaml")
	err := viper.ReadConfig(bytes.NewBufferString(`
ai_provider: openai
ai_model: gpt-5.4-mini
ai_api_key: top-level-key
ai_base_url: http://127.0.0.1:8000/v1
ai_timeout: 45s
ai_max_tokens: 1024
services:
  my-service-1:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`))
	if err != nil {
		t.Fatalf("error reading config: %v", err)
	}

	viper.Set("service", "my-service-1")
	c := NewConfig(nil)

	for key, want := range map[string]interface{}{
		"ai_provider":   "openai",
		"ai_model":      "gpt-5.4-mini",
		"ai_api_key":    "top-level-key",
		"ai_base_url":   "http://127.0.0.1:8000/v1",
		"ai_timeout":    "45s",
		"ai_max_tokens": 1024,
	} {
		if got, ok := c.Vars[key]; !ok || got != want {
			t.Fatalf("Vars[%q] = %#v, want %#v", key, got, want)
		}
	}
}

func TestNewConfig_TargetsConfigAlias(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	err := viper.ReadConfig(bytes.NewBufferString(`
targets:
  my-target-1:
    loglevel: debug
    vars:
      key1: value1
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`))
	if err != nil {
		t.Fatalf("failed to read config: %v", err)
	}
	viper.Set("target", "my-target-1")

	cfg := NewConfig(nil)
	if cfg.Error != nil {
		t.Fatalf("NewConfig() error = %v, want nil", cfg.Error)
	}
	if cfg.ServiceName != "my-target-1" {
		t.Errorf("ServiceName: got = %q, want = %q", cfg.ServiceName, "my-target-1")
	}
	if cfg.LogLevel != "debug" {
		t.Errorf("LogLevel: got = %q, want = %q", cfg.LogLevel, "debug")
	}
	if len(cfg.Policy.ControlCatalogs) != 1 || cfg.Policy.ControlCatalogs[0] != "FINOS-CCC" {
		t.Errorf("ControlCatalogs: got = %v, want = [FINOS-CCC]", cfg.Policy.ControlCatalogs)
	}
	if got := cfg.GetString("key1"); got != "value1" {
		t.Errorf("Vars[key1]: got = %q, want = %q", got, "value1")
	}
}

func TestNewConfig_TargetWinsOverService(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	err := viper.ReadConfig(bytes.NewBufferString(`
services:
  legacy-service:
    policy:
      catalogs: ["LEGACY"]
      applicability: ["legacy"]
targets:
  my-target-1:
    policy:
      catalogs: ["FINOS-CCC"]
      applicability: ["tlp_green"]
`))
	if err != nil {
		t.Fatalf("failed to read config: %v", err)
	}
	viper.Set("service", "legacy-service")
	viper.Set("target", "my-target-1")

	cfg := NewConfig(nil)
	if cfg.Error != nil {
		t.Fatalf("NewConfig() error = %v, want nil", cfg.Error)
	}
	if cfg.ServiceName != "my-target-1" {
		t.Errorf("ServiceName: got = %q, want = %q", cfg.ServiceName, "my-target-1")
	}
	if len(cfg.Policy.ControlCatalogs) != 1 || cfg.Policy.ControlCatalogs[0] != "FINOS-CCC" {
		t.Errorf("ControlCatalogs: got = %v, want = [FINOS-CCC]", cfg.Policy.ControlCatalogs)
	}
}

func TestNewConfig_ErrorHintsWhenNameOnlyInLegacyServices(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	err := viper.ReadConfig(bytes.NewBufferString(`
targets:
  tgt1:
    policy:
      catalogs: ["FINOS-CCC"]
      applicability: ["tlp_green"]
services:
  svc1:
    policy:
      catalogs: ["FINOS-CCC"]
      applicability: ["tlp_green"]
`))
	if err != nil {
		t.Fatalf("failed to read config: %v", err)
	}
	viper.Set("service", "svc1")

	cfg := NewConfig(nil)
	if cfg.Error == nil {
		t.Fatal("NewConfig() error = nil, want policy error with legacy-services hint")
	}
	if !strings.Contains(cfg.Error.Error(), "legacy services key") {
		t.Errorf("error %q is missing the legacy services hint", cfg.Error.Error())
	}
}

func TestNewConfig_ErrorListsDefinedTargetsWhenNameIsNotOne(t *testing.T) {
	const cfgYAML = `
targets:
  myService1:
    vars:
      owner: example
    policy:
      catalogs: ["FINOS-CCC"]
      applicability: ["tlp_green"]
  other-target:
    vars:
      owner: example
`
	tests := []struct {
		name     string
		running  string
		wantHint bool
	}{
		{name: "name not in targets", running: "my-target", wantHint: true},
		// other-target has no policy, so these reach the invalid-policy
		// branch where undefinedTargetHint runs.
		{name: "name matches a policy-less target", running: "other-target"},
		{name: "name matches a policy-less target ignoring case", running: "OTHER-TARGET"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			viper.SetConfigType("yaml")
			if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
				t.Fatalf("failed to read config: %v", err)
			}
			viper.Set("target", tt.running)

			cfg := NewConfig(nil)
			if tt.wantHint {
				want := `target "my-target" is not defined under targets (defined: myservice1, other-target)`
				if cfg.Error == nil || !strings.Contains(cfg.Error.Error(), want) {
					t.Fatalf("error = %v, want it to contain %q", cfg.Error, want)
				}
				return
			}
			if cfg.Error == nil {
				t.Fatal("error = nil, want the invalid policy error for the policy-less target")
			}
			want := "invalid policy for service " + tt.running + ". applicability=0 catalogs=0"
			if cfg.Error.Error() != want {
				t.Errorf("error = %q, want %q", cfg.Error, want)
			}
		})
	}
}

func TestNewConfig_NoTargetHintWhenConfigDefinesNoTargets(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(bytes.NewBufferString("loglevel: debug\n")); err != nil {
		t.Fatalf("failed to read config: %v", err)
	}
	viper.Set("target", "my-target")

	cfg := NewConfig(nil)
	want := "invalid policy for service my-target. applicability=0 catalogs=0"
	if cfg.Error == nil || cfg.Error.Error() != want {
		t.Fatalf("error = %v, want %q", cfg.Error, want)
	}
}

func TestNewConfig_DoesNotInheritBoundFlagDefaultIntoVars(t *testing.T) {
	viper.Reset()
	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("ai-model", "", "")
	if err := viper.BindPFlag("ai_model", flags.Lookup("ai-model")); err != nil {
		t.Fatalf("failed to bind ai-model flag: %v", err)
	}
	viper.Set("service", "my-service-1")
	viper.Set("services.my-service-1.policy.catalogs", []string{"FINOS-CCC"})
	viper.Set("services.my-service-1.policy.applicability", []string{"tlp_green"})

	c := NewConfig(nil)
	if got, ok := c.Vars["ai_model"]; ok {
		t.Fatalf("did not expect bound flag default to be inherited into Vars, got %#v", got)
	}
}

func TestDefaultWritePath(t *testing.T) {
	path := defaultWritePath()

	if path == "" {
		t.Error("expected defaultWritePath to return a non-empty string")
	}

	if !strings.Contains(path, ".privateer") {
		t.Error("expected path to contain '.privateer'")
	}

	if !strings.Contains(path, "logs") {
		t.Error("expected path to contain 'logs'")
	}

	if again := defaultWritePath(); again != path {
		t.Errorf("expected defaultWritePath to be stable within a process, got '%s' then '%s'", path, again)
	}
}

func TestPrintSanitizedVars(t *testing.T) {
	logger := hclog.NewNullLogger()
	vars := map[string]interface{}{
		"token":    "secret-token",
		"password": "my-password",
		"username": "testuser",
	}

	printSanitizedVars(logger, vars)
}

func TestSanitizeVars(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		value    string
		expected string
	}{
		// Exact matches (existing behavior)
		{"exact token", "token", "val", "REDACTED"},
		{"exact auth", "auth", "val", "REDACTED"},
		{"exact password", "password", "val", "REDACTED"},
		{"exact secret", "secret", "val", "REDACTED"},
		{"exact apikey", "apikey", "val", "REDACTED"},
		{"exact api_key", "api_key", "val", "REDACTED"},
		{"exact ai_api_key", "ai_api_key", "val", "REDACTED"},

		// Compound keys (new behavior)
		{"compound clientsecret", "clientsecret", "val", "REDACTED"},
		{"compound authtoken", "authtoken", "val", "REDACTED"},
		{"compound apikey_v2", "apikey_v2", "val", "REDACTED"},
		{"compound my_api_key", "my_api_key", "val", "REDACTED"},
		{"compound AccessToken", "AccessToken", "val", "REDACTED"},
		{"compound ClientSecret", "ClientSecret", "val", "REDACTED"},
		{"compound PASSWORD_HASH", "PASSWORD_HASH", "val", "REDACTED"},

		// Non-sensitive keys should not be redacted
		{"safe username", "username", "val", "val"},
		{"safe region", "region", "val", "val"},
		{"safe endpoint", "endpoint", "val", "val"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vars := map[string]interface{}{tc.key: tc.value}
			result := sanitizeVars(vars)
			if result[tc.key] != tc.expected {
				t.Errorf("sanitizeVars(%q) = %q, want %q", tc.key, result[tc.key], tc.expected)
			}
		})
	}
}

func TestSanitizeVarsNested(t *testing.T) {
	vars := map[string]interface{}{
		"github": map[string]interface{}{
			"token":    "gh-secret",
			"username": "octocat",
			"nested": map[string]interface{}{
				"client_secret": "shh",
			},
		},
		"endpoints": []interface{}{
			map[string]interface{}{
				"apikey":  "leaked-key",
				"name":    "svc",
				"headers": map[string]interface{}{"authorization": "Bearer abc123"},
			},
		},
		"safe": "value",
	}

	result := sanitizeVars(vars)

	// The sanitizer must copy, never mutate: callers keep using the live
	// vars map after logging, and clobbering it would break config.Vars.
	if vars["github"].(map[string]interface{})["token"] != "gh-secret" {
		t.Error("sanitizeVars mutated its input")
	}

	github, ok := result["github"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected github to remain a map, got %T", result["github"])
	}
	if github["token"] != "REDACTED" {
		t.Errorf("nested token = %v, want REDACTED", github["token"])
	}
	if github["username"] != "octocat" {
		t.Errorf("nested username = %v, want octocat", github["username"])
	}
	nested, ok := github["nested"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected github.nested to remain a map, got %T", github["nested"])
	}
	if nested["client_secret"] != "REDACTED" {
		t.Errorf("deeply nested client_secret = %v, want REDACTED", nested["client_secret"])
	}

	endpoints, ok := result["endpoints"].([]interface{})
	if !ok {
		t.Fatalf("expected endpoints to remain a slice, got %T", result["endpoints"])
	}
	ep, ok := endpoints[0].(map[string]interface{})
	if !ok {
		t.Fatalf("expected endpoints[0] to remain a map, got %T", endpoints[0])
	}
	if ep["apikey"] != "REDACTED" {
		t.Errorf("apikey inside slice = %v, want REDACTED", ep["apikey"])
	}
	if ep["name"] != "svc" {
		t.Errorf("name inside slice = %v, want svc", ep["name"])
	}
	headers, ok := ep["headers"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected endpoints[0].headers to remain a map, got %T", ep["headers"])
	}
	if headers["authorization"] != "REDACTED" {
		t.Errorf("authorization header = %v, want REDACTED", headers["authorization"])
	}

	// A sensitive top-level key must redact its entire subtree
	sensitiveSubtree := sanitizeVars(map[string]interface{}{
		"github_token": map[string]interface{}{"user": "u", "value": "v"},
	})
	if sensitiveSubtree["github_token"] != "REDACTED" {
		t.Errorf("value under sensitive key = %v, want REDACTED", sensitiveSubtree["github_token"])
	}

	if result["safe"] != "value" {
		t.Errorf("safe = %v, want value", result["safe"])
	}
}

func TestSetupLogging(t *testing.T) {
	c := Config{
		WriteDirectory: "/tmp/test",
		Write:          false,
		LogLevel:       "Error",
	}

	c.SetupLogging("test-service", false)

	if c.Logger == nil {
		t.Error("expected logger to be set")
	}
}

func TestSetupLoggingOverviewSkipsFileCreation(t *testing.T) {
	tmpDir := path.Join(os.TempDir(), "privateer-test-overview")
	defer cleanupTmpDir(t, tmpDir)

	c := Config{
		WriteDirectory: tmpDir,
		Write:          true,
		LogLevel:       "Error",
	}

	c.SetupLogging(defaultServiceName, false)

	if c.Logger == nil {
		t.Error("expected logger to be set")
	}

	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Errorf("expected write directory %s to not be created for %s, but it exists", tmpDir, defaultServiceName)
	}
}

func TestSetupLoggingPluginCreatesFiles(t *testing.T) {
	tmpDir := path.Join(os.TempDir(), "privateer-test-plugin")
	defer cleanupTmpDir(t, tmpDir)

	c := Config{
		WriteDirectory: tmpDir,
		Write:          true,
		LogLevel:       "Error",
	}

	c.SetupLogging("my-plugin", false)

	if c.Logger == nil {
		t.Error("expected logger to be set")
	}

	logFilePath := path.Join(tmpDir, "my-plugin", "my-plugin.log")
	if _, err := os.Stat(logFilePath); os.IsNotExist(err) {
		t.Errorf("expected log file %s to be created for plugin, but it does not exist", logFilePath)
	}
}

func BenchmarkNewConfig(b *testing.B) {
	cfg := `
services:
  bench-service:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
    vars:
      key: value
`
	viper.Reset()
	viper.SetConfigType("yaml")
	if err := viper.ReadConfig(bytes.NewBufferString(cfg)); err != nil {
		b.Fatalf("error reading config: %v", err)
	}
	viper.Set("service", "bench-service")

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = NewConfig([]string{"key"})
	}
}

func BenchmarkSanitizeVars(b *testing.B) {
	vars := map[string]interface{}{
		"token":        "secret-token",
		"password":     "my-password",
		"api_key":      "abc123",
		"AccessToken":  "xyz",
		"username":     "testuser",
		"region":       "us-west-2",
		"endpoint":     "https://example.com",
		"clientsecret": "shh",
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = sanitizeVars(vars)
	}
}

func TestSetupLoggingFilesAndDirectories(t *testing.T) {
	tmpDir := path.Join(os.TempDir(), "privateer-test")
	defer cleanupTmpDir(t, tmpDir)

	logFilePath := path.Join(tmpDir, "test", "service.log")

	config := Config{
		WriteDirectory: tmpDir,
		Write:          true,
		LogLevel:       "Error",
	}

	writer := config.setupLoggingFilesAndDirectories(logFilePath)

	if writer == nil {
		t.Error("expected writer to be set")
	}
}

func TestSetupLoggingFilesAndDirectories_NoExtraFDLeak(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("/proc/self/fd is only available on Linux")
	}

	tmpDir := t.TempDir()
	logFilePath := filepath.Join(tmpDir, "nested", "service.log")

	c := Config{
		WriteDirectory: tmpDir,
		Write:          true,
		LogLevel:       "Error",
	}
	writer := c.setupLoggingFilesAndDirectories(logFilePath)
	if writer == nil {
		t.Fatal("expected writer to be set")
	}

	resolvedLogPath, err := filepath.EvalSymlinks(logFilePath)
	if err != nil {
		t.Fatalf("failed to resolve log file path: %v", err)
	}

	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatalf("failed to read /proc/self/fd: %v", err)
	}

	var openCount int
	for _, entry := range entries {
		target, err := os.Readlink(filepath.Join("/proc/self/fd", entry.Name()))
		if err != nil {
			continue
		}
		if target == resolvedLogPath {
			openCount++
		}
	}
	runtime.KeepAlive(writer)

	if openCount != 1 {
		t.Errorf("expected exactly 1 open file descriptor pointing to %s, got %d", resolvedLogPath, openCount)
	}
}

func TestNewConfig_VarsFromEnvironment(t *testing.T) {
	t.Run("Satisfies required vars from global env var", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Setenv("PVTR_VARS_TOKEN", "global-secret-token")

		cfgYAML := `
targets:
  test-target:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "test-target")

		cfg := NewConfig([]string{"token"})
		if cfg.Error != nil {
			t.Fatalf("expected no error when token is supplied via env, got: %v", cfg.Error)
		}
		if got := cfg.Vars["token"]; got != "global-secret-token" {
			t.Errorf("Vars[token] = %v, want 'global-secret-token'", got)
		}
	})

	t.Run("Satisfies hyphenated required vars with underscore env var", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)
		t.Setenv("PVTR_VARS_API_KEY", "api-key-value")

		cfgYAML := `
targets:
  test-target:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "test-target")

		cfg := NewConfig([]string{"api-key"})
		if cfg.Error != nil {
			t.Fatalf("expected no error when api-key is supplied via env, got: %v", cfg.Error)
		}
		if got := cfg.Vars["api-key"]; got != "api-key-value" {
			t.Errorf("Vars[api-key] = %v, want 'api-key-value'", got)
		}
	})

	t.Run("Precedence hierarchy: config < target config < PVTR_VARS_* < PVTR_SERVICES_* < PVTR_TARGETS_*", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		t.Setenv("PVTR_VARS_KEY1", "env-global-1")
		t.Setenv("PVTR_VARS_KEY2", "env-global-2")
		t.Setenv("PVTR_SERVICES_MY_TARGET_VARS_KEY2", "env-service-2")
		t.Setenv("PVTR_TARGETS_MY_TARGET_VARS_KEY2", "env-target-2")
		t.Setenv("PVTR_VARS_DYNAMIC_VAR", "dynamic-value")

		cfgYAML := `
vars:
  key1: config-global-1
  key2: config-global-2
  key3: config-global-3
targets:
  my-target:
    vars:
      key3: config-target-3
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "my-target")

		cfg := NewConfig(nil)
		if cfg.Error != nil {
			t.Fatalf("unexpected error: %v", cfg.Error)
		}

		// key1: overridden by PVTR_VARS_KEY1
		if got := cfg.Vars["key1"]; got != "env-global-1" {
			t.Errorf("key1 = %v, want 'env-global-1'", got)
		}
		// key2: overridden by PVTR_TARGETS_MY_TARGET_VARS_KEY2
		if got := cfg.Vars["key2"]; got != "env-target-2" {
			t.Errorf("key2 = %v, want 'env-target-2'", got)
		}
		// key3: config target wins when no env override is present
		if got := cfg.Vars["key3"]; got != "config-target-3" {
			t.Errorf("key3 = %v, want 'config-target-3'", got)
		}
		// dynamic var: sourced directly from env
		if got := cfg.Vars["dynamic_var"]; got != "dynamic-value" {
			t.Errorf("dynamic_var = %v, want 'dynamic-value'", got)
		}
	})

	t.Run("Discovers env-only vars not in config or requiredVars", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		// These env vars are not mentioned in config or requiredVars.
		// overlayEnvVars should still discover and inject them.
		t.Setenv("PVTR_VARS_EXTRA_TOKEN", "extra-value")
		t.Setenv("PVTR_TARGETS_MY_TARGET_VARS_BONUS", "bonus-value")

		cfgYAML := `
targets:
  my-target:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "my-target")

		cfg := NewConfig(nil) // no requiredVars
		if cfg.Error != nil {
			t.Fatalf("unexpected error: %v", cfg.Error)
		}
		if got := cfg.Vars["extra_token"]; got != "extra-value" {
			t.Errorf("Vars[extra_token] = %v, want 'extra-value'", got)
		}
		if got := cfg.Vars["bonus"]; got != "bonus-value" {
			t.Errorf("Vars[bonus] = %v, want 'bonus-value'", got)
		}
	})

	t.Run("Legacy services env prefix overrides global env", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		t.Setenv("PVTR_VARS_TOKEN", "global-token")
		t.Setenv("PVTR_SERVICES_LEGACY_SVC_VARS_TOKEN", "legacy-svc-token")

		cfgYAML := `
services:
  legacy-svc:
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("service", "legacy-svc")

		cfg := NewConfig([]string{"token"})
		if cfg.Error != nil {
			t.Fatalf("unexpected error: %v", cfg.Error)
		}
		if got := cfg.Vars["token"]; got != "legacy-svc-token" {
			t.Errorf("token = %v, want 'legacy-svc-token'", got)
		}
	})

	t.Run("Ignores PVTR_SERVICES env vars when config uses targets", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		t.Setenv("PVTR_SERVICES_MY_TARGET_VARS_TOKEN", "legacy-token")

		cfgYAML := `
targets:
  my-target:
    vars:
      token: original-token
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "my-target")

		cfg := NewConfig([]string{"token"})
		if cfg.Error != nil {
			t.Fatalf("unexpected error: %v", cfg.Error)
		}
		if got := cfg.Vars["token"]; got != "original-token" {
			t.Errorf("token = %v, want 'original-token' (services env ignored under targets config)", got)
		}
	})

	t.Run("Coerces env string to type of existing config value", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		t.Setenv("PVTR_VARS_MAX", "10")
		t.Setenv("PVTR_VARS_ENABLED", "true")
		t.Setenv("PVTR_VARS_RATIO", "3.14")
		t.Setenv("PVTR_VARS_STR", "new-str")

		cfgYAML := `
targets:
  my-target:
    vars:
      max: 5
      enabled: false
      ratio: 1.0
      str: old-str
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "my-target")

		cfg := NewConfig(nil)
		if cfg.Error != nil {
			t.Fatalf("unexpected error: %v", cfg.Error)
		}

		if got := cfg.GetInt("max"); got != 10 {
			t.Errorf("GetInt(max) = %v, want 10", got)
		}
		if got := cfg.GetBool("enabled"); got != true {
			t.Errorf("GetBool(enabled) = %v, want true", got)
		}
		if got := cfg.Vars["ratio"]; got != 3.14 {
			t.Errorf("Vars[ratio] = %v (%T), want 3.14 (float64)", got, got)
		}
		if got := cfg.GetString("str"); got != "new-str" {
			t.Errorf("GetString(str) = %v, want 'new-str'", got)
		}
	})

	t.Run("Updates all keys that normalize to the same form deterministically", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		t.Setenv("PVTR_VARS_API_KEY", "secret-from-env")

		cfgYAML := `
targets:
  my-target:
    vars:
      api-key: stale-hyphen
      api_key: stale-underscore
    policy:
      catalogs:
        - FINOS-CCC
      applicability: ["tlp_green"]
`
		viper.SetConfigType("yaml")
		if err := viper.ReadConfig(bytes.NewBufferString(cfgYAML)); err != nil {
			t.Fatalf("error reading config: %v", err)
		}
		viper.Set("target", "my-target")

		cfg := NewConfig([]string{"api-key"})
		if cfg.Error != nil {
			t.Fatalf("unexpected error: %v", cfg.Error)
		}

		if got := cfg.Vars["api-key"]; got != "secret-from-env" {
			t.Errorf("Vars[api-key] = %v, want 'secret-from-env'", got)
		}
		if got := cfg.Vars["api_key"]; got != "secret-from-env" {
			t.Errorf("Vars[api_key] = %v, want 'secret-from-env'", got)
		}
	})
}

func TestNewConfig_MultipleValidationErrorsJoined(t *testing.T) {
	t.Run("Combines policy error and missing required variables", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		viper.Set("target", "service-a")
		viper.Set("targets.service-a.policy.catalogs", []string{})
		viper.Set("targets.service-a.policy.applicability", []string{})

		cfg := NewConfig([]string{"missing-token"})
		if cfg.Error == nil {
			t.Fatal("expected error, got nil")
		}

		errMsg := cfg.Error.Error()
		if !strings.Contains(errMsg, "invalid policy for service service-a") {
			t.Errorf("expected error to contain policy validation failure, got: %q", errMsg)
		}
		if !strings.Contains(errMsg, "missing required variables: [missing-token]") {
			t.Errorf("expected error to contain missing variables failure, got: %q", errMsg)
		}
	})

	t.Run("Combines policy error, missing vars, and bad output type", func(t *testing.T) {
		viper.Reset()
		t.Cleanup(viper.Reset)

		viper.Set("target", "service-b")
		viper.Set("output", "unsupported-format")
		viper.Set("targets.service-b.policy.catalogs", []string{})
		viper.Set("targets.service-b.policy.applicability", []string{})

		cfg := NewConfig([]string{"required-key"})
		if cfg.Error == nil {
			t.Fatal("expected error, got nil")
		}

		errMsg := cfg.Error.Error()
		if !strings.Contains(errMsg, "invalid policy for service service-b") {
			t.Errorf("expected error to contain policy validation failure, got: %q", errMsg)
		}
		if !strings.Contains(errMsg, "missing required variables: [required-key]") {
			t.Errorf("expected error to contain missing variables failure, got: %q", errMsg)
		}
		if !strings.Contains(errMsg, "bad output type") {
			t.Errorf("expected error to contain bad output type failure, got: %q", errMsg)
		}
	})
}

func TestNewConfig_LogLevelPrecedence(t *testing.T) {
	baseYAML := `
loglevel: info
targets:
  my-target:
    loglevel: warn
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	legacyYAML := `
loglevel: info
services:
  my-service:
    loglevel: warn
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	topOnlyYAML := `
loglevel: info
targets:
  my-target:
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	noLevelYAML := `
targets:
  my-target:
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`

	cases := []struct {
		name        string
		yaml        string
		target      string
		flagArgs    []string
		env         string
		magicCookie string
		bindFlag    bool
		want        string
	}{
		{
			name:     "explicit --loglevel beats env, target, and top-level",
			yaml:     baseYAML,
			target:   "my-target",
			flagArgs: []string{"--loglevel=debug"},
			env:      "trace",
			bindFlag: true,
			want:     "debug",
		},
		{
			name:     "whitespace-padded --loglevel is trimmed",
			yaml:     baseYAML,
			target:   "my-target",
			flagArgs: []string{"--loglevel", " debug "},
			bindFlag: true,
			want:     "debug",
		},
		{
			name:     "explicit --loglevel matching default still beats target",
			yaml:     baseYAML,
			target:   "my-target",
			flagArgs: []string{"--loglevel=error"},
			bindFlag: true,
			want:     "error",
		},
		{
			name:     "PVTR_LOGLEVEL beats target, top-level, and unbound flag default",
			yaml:     baseYAML,
			target:   "my-target",
			env:      "debug",
			bindFlag: true,
			want:     "debug",
		},
		{
			name:     "PVTR_LOGLEVEL beats legacy services target loglevel",
			yaml:     legacyYAML,
			target:   "my-service",
			env:      "trace",
			bindFlag: true,
			want:     "trace",
		},
		{
			name:     "target loglevel beats top-level and flag default when flag and env are unset",
			yaml:     baseYAML,
			target:   "my-target",
			bindFlag: true,
			want:     "warn",
		},
		{
			name:     "top-level loglevel beats flag default when target loglevel is unset",
			yaml:     topOnlyYAML,
			target:   "my-target",
			bindFlag: true,
			want:     "info",
		},
		{
			name:     "empty --loglevel flag falls through to PVTR_LOGLEVEL",
			yaml:     baseYAML,
			target:   "my-target",
			flagArgs: []string{"--loglevel="},
			env:      "debug",
			bindFlag: true,
			want:     "debug",
		},
		{
			name:     "empty PVTR_LOGLEVEL falls through to target loglevel",
			yaml:     baseYAML,
			target:   "my-target",
			env:      "   ",
			bindFlag: true,
			want:     "warn",
		},
		{
			name:     "flag default applies when no loglevel is configured",
			yaml:     noLevelYAML,
			target:   "my-target",
			bindFlag: true,
			want:     "error",
		},
		{
			name:   "fallback Error applies when no flag or config is set",
			yaml:   noLevelYAML,
			target: "my-target",
			want:   "Error",
		},
		{
			name:        "old pvtr forwarding --loglevel=error under magic cookie does not shadow target loglevel",
			yaml:        baseYAML,
			target:      "my-target",
			flagArgs:    []string{"--loglevel=error"},
			magicCookie: "privateer.plugin",
			bindFlag:    true,
			want:        "warn",
		},
		{
			name:        "old pvtr forwarding --loglevel=debug under magic cookie applies when target has no loglevel",
			yaml:        topOnlyYAML,
			target:      "my-target",
			flagArgs:    []string{"--loglevel=debug"},
			magicCookie: "privateer.plugin",
			bindFlag:    true,
			want:        "debug",
		},
		{
			name:        "new pvtr passing PVTR_LOGLEVEL under magic cookie beats target loglevel",
			yaml:        baseYAML,
			target:      "my-target",
			env:         "debug",
			magicCookie: "privateer.plugin",
			bindFlag:    true,
			want:        "debug",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			viper.Reset()
			configload.BindBaseFlags(nil)
			t.Cleanup(func() {
				viper.Reset()
				configload.BindBaseFlags(nil)
			})

			t.Setenv("PVTR_LOGLEVEL", tc.env)
			t.Setenv(pluginMagicCookieKey, tc.magicCookie)

			if tc.bindFlag {
				fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
				fs.StringP("loglevel", "l", "error", "")
				if err := fs.Parse(tc.flagArgs); err != nil {
					t.Fatalf("parse flags: %v", err)
				}
				if err := viper.BindPFlag("loglevel", fs.Lookup("loglevel")); err != nil {
					t.Fatalf("bind flag: %v", err)
				}
				configload.BindBaseFlags(fs)
			}

			viper.SetConfigType("yaml")
			if err := viper.ReadConfig(bytes.NewBufferString(tc.yaml)); err != nil {
				t.Fatalf("read config: %v", err)
			}
			viper.Set("target", tc.target)

			cfg := NewConfig(nil)
			if cfg.Error != nil {
				t.Fatalf("unexpected config error: %v", cfg.Error)
			}
			if cfg.LogLevel != tc.want {
				t.Errorf("LogLevel = %q, want %q", cfg.LogLevel, tc.want)
			}
		})
	}
}

func TestNewConfig_InvasivePrecedence(t *testing.T) {
	topTrueTargetFalse := `
invasive: true
targets:
  prod:
    invasive: false
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	legacyTopTrueTargetFalse := `
invasive: true
services:
  prod:
    invasive: false
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	topTrueTargetOmitted := `
invasive: true
targets:
  staging:
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	topFalseTargetTrue := `
invasive: false
targets:
  staging:
    invasive: true
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`
	neitherSet := `
targets:
  staging:
    policy:
      catalogs: [osps-baseline]
      applicability: [maturity-1]
`

	cases := []struct {
		name   string
		yaml   string
		target string
		env    string
		want   bool
	}{
		{
			name:   "target invasive false overrides top-level invasive true",
			yaml:   topTrueTargetFalse,
			target: "prod",
			want:   false,
		},
		{
			name:   "legacy services target invasive false overrides top-level invasive true",
			yaml:   legacyTopTrueTargetFalse,
			target: "prod",
			want:   false,
		},
		{
			name:   "target omitting invasive inherits top-level invasive true",
			yaml:   topTrueTargetOmitted,
			target: "staging",
			want:   true,
		},
		{
			name:   "target invasive true overrides top-level invasive false",
			yaml:   topFalseTargetTrue,
			target: "staging",
			want:   true,
		},
		{
			name:   "defaults to false when neither top-level nor target sets invasive",
			yaml:   neitherSet,
			target: "staging",
			want:   false,
		},
		{
			name:   "PVTR_INVASIVE true overrides target invasive false",
			yaml:   topTrueTargetFalse,
			target: "prod",
			env:    "true",
			want:   true,
		},
		{
			name:   "PVTR_INVASIVE false overrides target invasive true",
			yaml:   topFalseTargetTrue,
			target: "staging",
			env:    "false",
			want:   false,
		},
		{
			name:   "blank PVTR_INVASIVE fails closed to false",
			yaml:   topTrueTargetOmitted,
			target: "staging",
			env:    "   ",
			want:   false,
		},
		{
			name:   "invalid PVTR_INVASIVE fails closed to false",
			yaml:   topFalseTargetTrue,
			target: "staging",
			env:    "notabool",
			want:   false,
		},
		{
			name:   "no target uses top-level invasive",
			yaml:   topTrueTargetFalse,
			target: "",
			want:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withEnvAwareViper(t)

			t.Setenv("PVTR_INVASIVE", tc.env)

			viper.SetConfigType("yaml")
			if err := viper.ReadConfig(bytes.NewBufferString(tc.yaml)); err != nil {
				t.Fatalf("read config: %v", err)
			}
			viper.Set("target", tc.target)

			cfg := NewConfig(nil)
			if cfg.Error != nil {
				t.Fatalf("unexpected config error: %v", cfg.Error)
			}
			if cfg.Invasive != tc.want {
				t.Errorf("Invasive = %v, want %v", cfg.Invasive, tc.want)
			}
		})
	}
}
