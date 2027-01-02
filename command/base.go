// Package command provides command-line interface functionality for Privateer plugins.
package command

// Wontfix: Logging in this file has unexpected behavior related to the WriteDirectory and loglevel values.

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	yaml "go.yaml.in/yaml/v3"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// SetBase sets the flags that are universal to every command. These are safe to
// place on a shared root because they apply to all subcommands. Execution-only
// flags live in SetRunFlags so their shorthands (e.g. -o) do not collide with
// sibling subcommands such as generate-plugin's --output-dir.
func SetBase(cmd *cobra.Command) {
	cmd.PersistentFlags().StringP("config", "c", "", "Configuration file, JSON or YAML (if omitted, falls back to ./config.yml then ~/.privateer/config.yml; a ./config.yml found through fallback cannot set ai_base_url, autoinstall, binaries-path or hub-url, or turn off require-signed-plugins)")
	_ = viper.BindPFlag("config", cmd.PersistentFlags().Lookup("config"))

	cmd.PersistentFlags().StringP("loglevel", "l", "error", "Log level (trace, debug, info, warn, error, off)")
	_ = viper.BindPFlag("loglevel", cmd.PersistentFlags().Lookup("loglevel"))

	cmd.PersistentFlags().BoolP("help", "h", false, "Give me a heading! Help for the specified command")

	// Let config.NewConfig and subprocess launchers distinguish an explicit
	// --loglevel flag from its default and config values.
	configload.BindBaseFlags(cmd.PersistentFlags())
}

// Warnings printed when a run is given a flag that has no effect. pflag
// prints them as "Flag --<name> has been deprecated, <message>".
const (
	deprecatedTestSuitesMsg = "it has no effect, so -t does not choose a target; to run one target, use --target"
	deprecatedSilentMsg     = "it has no effect; use --loglevel to change how much is logged"
)

// SetRunFlags registers the execution-specific flags on the command that runs a
// plugin (the pvtr `run` command, or a plugin binary's root). These are kept off
// the shared root so their shorthands cannot collide with other subcommands.
func SetRunFlags(cmd *cobra.Command) {
	cmd.PersistentFlags().StringP("write-directory", "w", "evaluation_results", "Directory to write evaluation results to")
	_ = viper.BindPFlag("write-directory", cmd.PersistentFlags().Lookup("write-directory"))

	cmd.PersistentFlags().StringP("service", "s", "", "Named service to execute from the config (alias for --target)")
	_ = viper.BindPFlag("service", cmd.PersistentFlags().Lookup("service"))

	// No shorthand: -t belongs to the deprecated --test-suites below.
	cmd.PersistentFlags().String("target", "", "Named target to execute from the config")
	_ = viper.BindPFlag("target", cmd.PersistentFlags().Lookup("target"))

	// Let config.TargetName rank explicitly passed --target/--service flags
	// above env and config values; viper can't compare across the two keys.
	config.BindTargetFlags(cmd.PersistentFlags())

	// --test-suites and --silent are still accepted, so existing scripts keep
	// working, but nothing reads them: the run harness does not pass them to
	// plugins, and plugins do not read them. Marking them deprecated hides them
	// from help and prints a warning when one is used, so a run such as
	// `-t my-target`, which used to run every target without a word, says what
	// to use instead.
	cmd.PersistentFlags().StringP("test-suites", "t", "default", "Named set of test sets to execute from the plugin")
	_ = viper.BindPFlag("test-suites", cmd.PersistentFlags().Lookup("test-suites"))
	_ = cmd.PersistentFlags().MarkDeprecated("test-suites", deprecatedTestSuitesMsg)

	cmd.PersistentFlags().BoolP("silent", "", false, "Only show essential log information")
	_ = viper.BindPFlag("silent", cmd.PersistentFlags().Lookup("silent"))
	_ = cmd.PersistentFlags().MarkDeprecated("silent", deprecatedSilentMsg)

	cmd.PersistentFlags().BoolP("write", "", true, "Keep all of the detailed result outputs in a file. Disabling does not disable log files")
	_ = viper.BindPFlag("write", cmd.PersistentFlags().Lookup("write"))

	cmd.PersistentFlags().StringP("output", "o", "yaml", "Output format for results: yaml, json, sarif, gemara, junit, or markdown")
	_ = viper.BindPFlag("output", cmd.PersistentFlags().Lookup("output"))

	cmd.PersistentFlags().BoolP("include-payload", "", false, "Include the raw evaluated payload in results output (large; useful for tracing)")
	_ = viper.BindPFlag("include-payload", cmd.PersistentFlags().Lookup("include-payload"))

	// Only meaningful to harnesses running multiple plugins; a plugin binary
	// carrying this flag simply ignores it.
	cmd.PersistentFlags().Int("concurrency", 1, "Max plugins to run in parallel; 0 means one per CPU; capped at 100 or the CPU count, whichever is larger; must not be negative")
	_ = viper.BindPFlag("concurrency", cmd.PersistentFlags().Lookup("concurrency"))

	// Also only meaningful to harnesses: pvtr run stops a plugin that runs
	// longer than this.
	cmd.PersistentFlags().String("timeout", "", "Stop a plugin that runs longer than this Go duration, such as 30m; 0 or empty means no limit; a target's own timeout in the config wins")
	_ = viper.BindPFlag("timeout", cmd.PersistentFlags().Lookup("timeout"))
}

// ReadConfig reads the configuration file. If --config is explicitly provided,
// that exact path is used. Otherwise, it searches ./config.yml and
// ~/.privateer/config.yml and loads the first one found.
//
// A config found in the working directory comes with whatever checkout or
// directory the user happens to run in, so it is not trusted with the keys
// that choose which binaries run and where credentials go (see
// workingDirRestrictedKeys). Those keys come from ~/.privateer/config.yml
// instead, and a flag or PVTR_* environment variable still overrides them.
// A working-directory config may turn require-signed-plugins on, never off.
// Passing the file with --config (or PVTR_CONFIG) trusts it in full.
func ReadConfig() {
	// Namespace env overrides so only PVTR_* vars are recognized,
	// preventing accidental or malicious collisions on shared systems.
	viper.SetEnvPrefix("PVTR")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()

	configPath := viper.GetString("config")
	homeConfigDir := ""
	if configPath != "" {
		viper.SetConfigFile(configPath)
	} else {
		viper.SetConfigName("config")
		viper.SetConfigType("yml")
		viper.AddConfigPath(".")
		home, err := os.UserHomeDir()
		if err == nil {
			homeConfigDir = filepath.Join(home, ".privateer")
			viper.AddConfigPath(homeConfigDir)
		}
	}

	err := viper.ReadInConfig()
	var notFound viper.ConfigFileNotFoundError
	if errors.As(err, &notFound) && configPath == "" {
		err = nil
	}
	if err == nil && configPath == "" {
		err = restrictWorkingDirConfig(homeConfigDir)
	}
	// Recorded for what must not run on a config that failed to load, such as
	// pvtr update --prune.
	configload.Record(err)
	if err != nil {
		log.Print("[ERROR] " + err.Error())
	}
}

// Config keys a config file found in the working directory may not set.
const (
	aiBaseURLKey            = "ai_base_url"
	autoinstallKey          = "autoinstall"
	binariesPathKey         = "binaries-path"
	hubURLKey               = "hub-url"
	requireSignedPluginsKey = "require-signed-plugins"
)

// workingDirRestrictedKeys are the keys ReadConfig does not take from a
// config file it found in the working directory.
var workingDirRestrictedKeys = []string{aiBaseURLKey, autoinstallKey, binariesPathKey, hubURLKey, requireSignedPluginsKey}

// workingDirRestrictedVarKeys are the restricted keys a target reads from its
// vars as well as from the top level. ReadConfig drops them at any depth of a
// working-directory config, since vars override the top level and PVTR_*
// environment variables alike.
var workingDirRestrictedVarKeys = []string{aiBaseURLKey}

// restrictWorkingDirConfig replaces the restricted keys of a config file that
// ReadConfig found in the working directory with those of the home config,
// ~/.privateer/config.yml in homeConfigDir. Other keys keep the working
// directory's values. require-signed-plugins ends up on when either file
// turns it on. Flags and PVTR_* environment variables sit above the config
// layer, so they still override the result.
//
// It does nothing when the config found is the home config itself, or when no
// config was found.
func restrictWorkingDirConfig(homeConfigDir string) error {
	used := viper.ConfigFileUsed()
	if used == "" {
		return nil
	}
	if homeConfigDir != "" && sameDir(filepath.Dir(used), homeConfigDir) {
		return nil
	}

	// Parse the file the same way ReadInConfig reads it: as YAML, whatever
	// its extension. Working on the raw map keeps dotted keys, empty maps
	// and null values exactly as viper stores them.
	// If parsing fails, drop the whole config layer so no restricted key
	// survives in it.
	settings := map[string]any{}
	raw, err := os.ReadFile(used)
	if err == nil {
		err = yaml.Unmarshal(raw, &settings)
	}
	if err != nil {
		if resetErr := viper.ReadConfig(strings.NewReader("")); resetErr != nil {
			return errors.Join(err, resetErr)
		}
		return err
	}

	// viper matches keys without regard to case, so a key is restricted in
	// any case, and any spelling of require-signed-plugins that turns it on
	// counts.
	var ignored []string
	workingDirRequiresSigned := false
	for key, value := range settings {
		lower := strings.ToLower(key)
		if !slices.Contains(workingDirRestrictedKeys, lower) {
			continue
		}
		if !slices.Contains(ignored, lower) {
			ignored = append(ignored, lower)
		}
		if lower == requireSignedPluginsKey && isTrue(value) {
			workingDirRequiresSigned = true
		}
		delete(settings, key)
	}
	for _, key := range workingDirRestrictedVarKeys {
		ignored = append(ignored, dropNestedKey(settings, key, "")...)
	}
	slices.Sort(ignored)
	ignored = slices.Compact(ignored)

	var homeErr error
	if homeConfigDir != "" {
		home := viper.New()
		home.SetConfigName("config")
		home.SetConfigType("yml")
		home.AddConfigPath(homeConfigDir)
		err := home.ReadInConfig()
		var notFound viper.ConfigFileNotFoundError
		switch {
		case errors.As(err, &notFound):
		case err != nil:
			// The restricted keys still leave the config layer below, so
			// nothing runs on the working directory's values, but the load
			// is recorded as failed: without the home config they fall back
			// to their defaults, with require-signed-plugins off.
			homeErr = fmt.Errorf("reading home config %s, which sets the keys a working-directory config cannot: %w", home.ConfigFileUsed(), err)
		default:
			for _, key := range workingDirRestrictedKeys {
				if home.InConfig(key) {
					settings[key] = home.Get(key)
				}
			}
		}
	}
	if workingDirRequiresSigned {
		settings[requireSignedPluginsKey] = true
	}

	// Only ReadConfig replaces the config layer, so empty it before merging
	// the restricted settings back in.
	if err := viper.ReadConfig(strings.NewReader("")); err != nil {
		return err
	}
	if err := viper.MergeConfigMap(settings); err != nil {
		return err
	}

	for _, key := range ignored {
		if key == requireSignedPluginsKey && workingDirRequiresSigned {
			continue
		}
		log.Printf("[WARN] ignoring %s in %s: a config file found in the working directory cannot set it. "+
			"Set it in ~/.privateer/config.yml, with a flag or PVTR_* environment variable, or pass the file with --config to trust it.", key, used)
	}
	return homeErr
}

// dropNestedKey deletes key, in any case, from every map nested below m, and
// returns the dotted path of each value it deleted. A key is also matched as
// the last segment of a dotted name such as "vars.ai_base_url", which viper
// resolves like the nested form. The top level of m itself is left alone when
// prefix is empty: workingDirRestrictedKeys already covers it.
func dropNestedKey(m map[string]any, key, prefix string) []string {
	var dropped []string
	for name, value := range m {
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		segments := strings.Split(strings.ToLower(name), ".")
		if segments[len(segments)-1] == key && (prefix != "" || len(segments) > 1) {
			delete(m, name)
			dropped = append(dropped, strings.ToLower(path))
			continue
		}
		switch nested := value.(type) {
		case map[string]any:
			dropped = append(dropped, dropNestedKey(nested, key, path)...)
		case map[any]any:
			for nestedName, nestedValue := range nested {
				asString := fmt.Sprint(nestedName)
				sub := map[string]any{asString: nestedValue}
				if got := dropNestedKey(sub, key, path); len(got) > 0 {
					dropped = append(dropped, got...)
					if _, kept := sub[asString]; kept {
						nested[nestedName] = sub[asString]
					} else {
						delete(nested, nestedName)
					}
				}
			}
		}
	}
	return dropped
}

// sameDir reports whether a and b name the same directory, following
// symlinks, so a run from inside ~/.privateer still counts as the home config.
func sameDir(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ai, bi)
}

// isTrue reports whether a working-directory value turns
// require-signed-plugins on. It reads the value the way
// config.RequireSignedPlugins does, failing closed: only a null, a false
// boolean, a string strconv.ParseBool reads as false, or a numeric zero is off.
func isTrue(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		return err != nil || b
	case int:
		return v != 0
	case uint64:
		return v != 0
	case float64:
		return v != 0
	}
	return true
}
