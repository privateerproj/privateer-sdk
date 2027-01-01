// Package command provides command-line interface functionality for Privateer plugins.
package command

// Wontfix: Logging in this file has unexpected behavior related to the WriteDirectory and loglevel values.

import (
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/configload"
)

// SetBase sets the flags that are universal to every command. These are safe to
// place on a shared root because they apply to all subcommands. Execution-only
// flags live in SetRunFlags so their shorthands (e.g. -o) do not collide with
// sibling subcommands such as generate-plugin's --output-dir.
func SetBase(cmd *cobra.Command) {
	cmd.PersistentFlags().StringP("config", "c", "", "Configuration file, JSON or YAML (if omitted, falls back to ./config.yml then ~/.privateer/config.yml)")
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

	cmd.PersistentFlags().StringP("output", "o", "yaml", "Output format for results: yaml, json, sarif, gemara, or markdown")
	_ = viper.BindPFlag("output", cmd.PersistentFlags().Lookup("output"))

	cmd.PersistentFlags().BoolP("include-payload", "", false, "Include the raw evaluated payload in results output (large; useful for tracing)")
	_ = viper.BindPFlag("include-payload", cmd.PersistentFlags().Lookup("include-payload"))

	// Only meaningful to harnesses running multiple plugins; a plugin binary
	// carrying this flag simply ignores it.
	cmd.PersistentFlags().Int("concurrency", 1, "Max plugins to run in parallel; 0 means one per CPU; capped at 100 or the CPU count, whichever is larger; must not be negative")
	_ = viper.BindPFlag("concurrency", cmd.PersistentFlags().Lookup("concurrency"))
}

// ReadConfig reads the configuration file. If --config is explicitly provided,
// that exact path is used. Otherwise, it searches ./config.yml and ~/.privateer/config.yml.
func ReadConfig() {
	// Namespace env overrides so only PVTR_* vars are recognized,
	// preventing accidental or malicious collisions on shared systems.
	viper.SetEnvPrefix("PVTR")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	viper.AutomaticEnv()

	configPath := viper.GetString("config")
	if configPath != "" {
		viper.SetConfigFile(configPath)
	} else {
		viper.SetConfigName("config")
		viper.SetConfigType("yml")
		viper.AddConfigPath(".")
		home, err := os.UserHomeDir()
		if err == nil {
			viper.AddConfigPath(filepath.Join(home, ".privateer"))
		}
	}

	err := viper.ReadInConfig()
	var notFound viper.ConfigFileNotFoundError
	if errors.As(err, &notFound) && configPath == "" {
		err = nil
	}
	// Recorded for what must not run on a config that failed to load, such as
	// pvtr update --prune.
	configload.Record(err)
	if err != nil {
		log.Print("[ERROR] " + err.Error())
	}
}
