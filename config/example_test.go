package config_test

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/spf13/viper"
)

// The package-level getters read the same viper state that command.ReadConfig
// fills from a config file, flags and PVTR_* environment variables. The
// examples set that state directly with viper.Set and reset it afterwards.

// NewConfig builds the Config a plugin runs with: the target's own settings
// win over the top-level ones, and vars from both are merged.
//
// NewConfig also reads vars from PVTR_VARS_* and PVTR_TARGETS_<TARGET>_VARS_*
// environment variables, which win over the config. The examples use var and
// target names no one exports, so their output does not depend on the
// environment they run in.
func ExampleNewConfig() {
	viper.Reset()
	defer viper.Reset()
	defer log.SetOutput(os.Stderr) // NewConfig points the standard logger at the plugin's logger

	viper.Set("target", "example-target")
	viper.Set("write", false) // keep the example from writing a log file
	viper.Set("vars", map[string]any{"example_owner": "privateerproj", "example_token": "from-top-level"})
	viper.Set("policy.catalogs", []string{"openssf/osps-baseline@v2026.08.26"})
	viper.Set("policy.applicability", []string{"Maturity Level 1"})
	viper.Set("targets.example-target.plugin", "github-repo")
	viper.Set("targets.example-target.vars", map[string]any{"example_token": "from-target", "example_repo": "pvtr"})

	cfg := config.NewConfig([]string{"example_token"})
	if cfg.Error != nil {
		fmt.Println("invalid config:", cfg.Error)
		return
	}
	fmt.Println("target:", cfg.ServiceName)
	fmt.Println("output:", cfg.Output)
	fmt.Println("catalogs:", cfg.Policy.ControlCatalogs)
	fmt.Println("applicability:", cfg.Policy.Applicability)
	fmt.Println("owner:", cfg.GetString("example_owner"))
	fmt.Println("repo:", cfg.GetString("example_repo"))
	fmt.Println("token:", cfg.GetString("example_token"))
	// Output:
	// target: example-target
	// output: yaml
	// catalogs: [openssf/osps-baseline@v2026.08.26]
	// applicability: [Maturity Level 1]
	// owner: privateerproj
	// repo: pvtr
	// token: from-target
}

// Config.Error collects every problem NewConfig found, so a plugin can report
// them all at once instead of failing on the first.
func ExampleNewConfig_invalid() {
	viper.Reset()
	defer viper.Reset()
	defer log.SetOutput(os.Stderr)

	viper.Set("write", false)
	viper.Set("output", "xml")

	cfg := config.NewConfig([]string{"example_token"})
	fmt.Println(cfg.Error)
	// Output:
	// missing required variables: [example_token]
	// bad output type, allowed output types are json, yaml, sarif, gemara, junit, or markdown
}

// The typed getters return the zero value when a var is missing or can't be
// read as the requested type, so a plugin can read optional settings without
// type assertions.
func ExampleConfig_GetString() {
	cfg := config.Config{Vars: map[string]any{
		"owner": "privateerproj",
		"port":  8080,
	}}
	fmt.Printf("%q\n", cfg.GetString("owner"))
	fmt.Printf("%q\n", cfg.GetString("port"))    // an int, not a string
	fmt.Printf("%q\n", cfg.GetString("missing")) // not set at all
	// Output:
	// "privateerproj"
	// ""
	// ""
}

func ExampleConfig_GetInt() {
	cfg := config.Config{Vars: map[string]any{"retries": 3, "timeout": "30s"}}
	fmt.Println(cfg.GetInt("retries"))
	fmt.Println(cfg.GetInt("timeout"))
	// Output:
	// 3
	// 0
}

func ExampleConfig_GetBool() {
	cfg := config.Config{Vars: map[string]any{"verbose": true, "dry_run": "true"}}
	fmt.Println(cfg.GetBool("verbose"))
	fmt.Println(cfg.GetBool("dry_run")) // the string "true" is parsed as a bool
	// Output:
	// true
	// true
}

func ExampleConfig_GetMap() {
	cfg := config.Config{Vars: map[string]any{
		"labels": map[string]any{"team": "security", "tier": 1},
	}}
	labels := cfg.GetMap("labels")
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Println(k, labels[k])
	}
	fmt.Println(cfg.GetMap("missing") == nil)
	// Output:
	// team security
	// tier 1
	// true
}

// The slice getters read both typed Go slices and decoded config lists
// (such as []interface{} from YAML, JSON, or TOML), returning nil if the key
// is missing, not a slice, or contains any element of the wrong type.
func ExampleConfig_GetStringSlice() {
	cfg := config.Config{Vars: map[string]any{
		"branches": []string{"main", "release"},
		"decoded":  []any{"main", "release"},
		"mixed":    []any{"main", 42},
	}}
	fmt.Println(cfg.GetStringSlice("branches"))
	fmt.Println(cfg.GetStringSlice("decoded"))
	fmt.Println(cfg.GetStringSlice("mixed") == nil)
	// Output:
	// [main release]
	// [main release]
	// true
}

func ExampleConfig_GetIntSlice() {
	cfg := config.Config{Vars: map[string]any{
		"ports":   []int{80, 443},
		"decoded": []any{float64(80), int64(443)},
	}}
	fmt.Println(cfg.GetIntSlice("ports"))
	fmt.Println(cfg.GetIntSlice("decoded"))
	// Output:
	// [80 443]
	// [80 443]
}

func ExampleConfig_GetBoolSlice() {
	cfg := config.Config{Vars: map[string]any{
		"flags":   []bool{true, false},
		"decoded": []any{true, false},
	}}
	fmt.Println(cfg.GetBoolSlice("flags"))
	fmt.Println(cfg.GetBoolSlice("decoded"))
	// Output:
	// [true false]
	// [true false]
}

// GetVar reports a var's Go type alongside its value, which helps explain why
// a typed getter returned a zero value.
func ExampleConfig_GetVar() {
	cfg := config.Config{Vars: map[string]any{
		"retries":  3,
		"branches": []any{"main"},
	}}
	for _, key := range []string{"retries", "branches", "missing"} {
		value, kind := cfg.GetVar(key)
		fmt.Println(key, value, kind)
	}
	// Output:
	// retries 3 int
	// branches [main] []interface {}
	// missing <nil> missing
}

// TargetName resolves the running target from the "target" key, falling back
// to the legacy "service" key.
func ExampleTargetName() {
	viper.Reset()
	defer viper.Reset()

	viper.Set("service", "legacy-name")
	fmt.Println(config.TargetName())

	viper.Set("target", "my-repo")
	fmt.Println(config.TargetName())
	// Output:
	// legacy-name
	// my-repo
}

// GetServices, GetServicePlugin and GetServiceVersion read the target
// definitions. A pinned version written as "v1.4.0" comes back as "1.4.0",
// the form the manifest and grc.store use.
func ExampleGetServices() {
	viper.Reset()
	defer viper.Reset()

	viper.Set("targets", map[string]any{
		"my-repo":  map[string]any{"plugin": "github-repo", "version": "v1.4.0"},
		"my-cloud": map[string]any{"plugin": "aws-account"},
	})

	names := make([]string, 0)
	for name := range config.GetServices() {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		version := config.GetServiceVersion(name)
		if version == "" {
			version = "(latest installed)"
		}
		fmt.Println(name, config.GetServicePlugin(name), version)
	}
	// Output:
	// my-cloud aws-account (latest installed)
	// my-repo github-repo 1.4.0
}

// GetBinariesPath returns the configured "binaries-path", or ~/.privateer/bin
// when none is set.
func ExampleGetBinariesPath() {
	viper.Reset()
	defer viper.Reset()

	home, _ := os.UserHomeDir()
	fmt.Println(config.GetBinariesPath() == filepath.Join(home, ".privateer", "bin"))

	viper.Set("binaries-path", "/opt/privateer/bin")
	fmt.Println(config.GetBinariesPath())
	// Output:
	// true
	// /opt/privateer/bin
}

// AutoInstall and RequireSignedPlugins are plain switches, set in the config
// file, by PVTR_AUTOINSTALL and PVTR_REQUIRE_SIGNED_PLUGINS, or by flags.
func ExampleAutoInstall() {
	viper.Reset()
	defer viper.Reset()

	fmt.Println(config.AutoInstall(), config.RequireSignedPlugins())
	viper.Set("autoinstall", true)
	viper.Set("require-signed-plugins", true)
	fmt.Println(config.AutoInstall(), config.RequireSignedPlugins())
	// Output:
	// false false
	// true true
}
