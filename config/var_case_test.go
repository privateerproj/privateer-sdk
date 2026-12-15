package config

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

// readConfigFor loads body as a config of the given type and selects target.
func readConfigFor(t *testing.T, configType, body, target string) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.SetConfigType(configType)
	if err := viper.ReadConfig(bytes.NewBufferString(body)); err != nil {
		t.Fatalf("failed to read config: %v", err)
	}
	viper.Set("target", target)
}

// Viper lowercases the keys of a config file. A plugin that names its vars
// with upper case letters must still find them, as required vars and through
// every getter.
func TestNewConfig_VarNamesWithUpperCase(t *testing.T) {
	for _, tc := range []struct {
		configType string
		body       string
	}{
		{"yaml", `
vars:
  orgName: acme
targets:
  svc:
    policy: {catalogs: [c], applicability: [a]}
    vars:
      apiToken: secret-x
      maxRepos: 3
      dryRun: true
      repoNames: [widgets, gadgets]
`},
		{"json", `{
  "vars": {"orgName": "acme"},
  "targets": {"svc": {
    "policy": {"catalogs": ["c"], "applicability": ["a"]},
    "vars": {"apiToken": "secret-x", "maxRepos": 3, "dryRun": true, "repoNames": ["widgets", "gadgets"]}
  }}
}`},
	} {
		t.Run(tc.configType, func(t *testing.T) {
			readConfigFor(t, tc.configType, tc.body, "svc")

			cfg := NewConfig([]string{"apiToken", "orgName", "maxRepos"})
			if cfg.Error != nil {
				t.Fatalf("NewConfig() error = %v, want nil: the config sets every required var", cfg.Error)
			}
			if got := cfg.GetString("apiToken"); got != "secret-x" {
				t.Errorf("GetString(apiToken) = %q, want secret-x", got)
			}
			if got := cfg.GetString("orgName"); got != "acme" {
				t.Errorf("GetString(orgName) = %q, want acme from the top-level vars", got)
			}
			if got := cfg.GetInt("maxRepos"); got != 3 {
				t.Errorf("GetInt(maxRepos) = %d, want 3", got)
			}
			if got := cfg.GetBool("dryRun"); !got {
				t.Error("GetBool(dryRun) = false, want true")
			}
			if got := cfg.GetStringSlice("repoNames"); !slices.Equal(got, []string{"widgets", "gadgets"}) {
				t.Errorf("GetStringSlice(repoNames) = %v, want [widgets gadgets]", got)
			}
		})
	}
}

// A required var the config does not set is still reported, in the case the
// plugin gave it.
func TestNewConfig_MissingVarWithUpperCaseIsReported(t *testing.T) {
	readConfigFor(t, "yaml", `
targets:
  svc:
    policy: {catalogs: [c], applicability: [a]}
    vars:
      apiToken: secret-x
`, "svc")

	cfg := NewConfig([]string{"apiToken", "repoName"})
	if cfg.Error == nil || !strings.Contains(cfg.Error.Error(), "missing required variables: [repoName]") {
		t.Fatalf("NewConfig() error = %v, want only repoName reported missing", cfg.Error)
	}
	if _, kind := cfg.GetVar("repoName"); kind != "missing" {
		t.Errorf("GetVar(repoName) type = %q, want missing", kind)
	}
}

// The environment still overrides a var the config file sets, whatever case
// the plugin reads it in, and a var set only in the environment keeps working.
func TestNewConfig_VarNamesWithUpperCaseFromEnvironment(t *testing.T) {
	readConfigFor(t, "yaml", `
targets:
  svc:
    policy: {catalogs: [c], applicability: [a]}
    vars:
      apiToken: from-file
`, "svc")
	t.Setenv("PVTR_VARS_APITOKEN", "from-env")
	t.Setenv("PVTR_VARS_REPONAME", "widgets")

	cfg := NewConfig([]string{"repoName"})
	if cfg.Error != nil {
		t.Fatalf("NewConfig() error = %v, want nil", cfg.Error)
	}
	if got := cfg.GetString("apiToken"); got != "from-env" {
		t.Errorf("GetString(apiToken) = %q, want from-env", got)
	}
	if got := cfg.GetString("repoName"); got != "widgets" {
		t.Errorf("GetString(repoName) = %q, want widgets", got)
	}
}

// An exact match wins over the lower case form, so a key held both ways reads
// as the one the caller named.
func TestGetVar_ExactNameWinsOverLowerCase(t *testing.T) {
	cfg := Config{Vars: map[string]interface{}{"apiToken": "exact", "apitoken": "lower"}}
	if got := cfg.GetString("apiToken"); got != "exact" {
		t.Errorf("GetString(apiToken) = %q, want exact", got)
	}
	if got := cfg.GetString("apitoken"); got != "lower" {
		t.Errorf("GetString(apitoken) = %q, want lower", got)
	}
	if got := cfg.GetString("APITOKEN"); got != "lower" {
		t.Errorf("GetString(APITOKEN) = %q, want lower", got)
	}
}
