// Package harness is the import surface for Privateer harnesses (the pvtr CLI
// and future similar tools) — the commands that drive plugins rather than the
// commands a plugin serves about itself.
//
// This is a separate, nested package by design, to exploit Go's per-package
// import resolution. Go computes a consumer's transitive dependency closure from
// the packages it actually imports, so isolating the harness commands here keeps
// their heavy dependency stack (internal/install, internal/publish, internal/oci,
// sigstore, oras, go-git, ...) out of the closure of anyone who does not import
// this package. Plugins import package command for NewPluginCommands and never
// touch this subpackage, so they don't compile or link against — or carry in
// their go.sum — the harness-only dependencies. Only harnesses, which import
// command/harness directly, take those on.
//
// Most of these are thin forwarders to implementations that still live in
// package command; a few (publish, login/logout) have already been relocated
// here. Either way the exported names match command's, so the pvtr CLI can
// migrate its imports (command.GetInstallCmd -> harness.GetInstallCmd, etc.)
// without a flag-day change. As each command's logic moves out of command/ and
// into here, package command sheds more of its install/publish/oci/git
// dependency stack, until it is purely the plugin-facing surface
// (NewPluginCommands, SetBase, ReadConfig).
//
// The plugin-facing helpers (NewPluginCommands, SetBase, ReadConfig) are
// deliberately NOT re-exported here: they stay in package command, which both
// plugins and harnesses continue to import directly.
package harness

import (
	"context"
	"fmt"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/command"
	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/internal/install"
	"github.com/privateerproj/privateer-sdk/shared"
)

// Type aliases (identity-preserving) so values cross the package boundary freely:
// harness.PluginPkg is literally command.PluginPkg, etc.
type (
	Writer       = command.Writer
	PluginPkg    = command.PluginPkg
	PluginError  = command.PluginError
	PluginErrors = command.PluginErrors
	PluginConfig = command.PluginConfig
	CatalogData  = command.CatalogData
	Req          = command.Req
)

// Exit-code values, identical to package command
const (
	TestPass      = shared.TestPass
	TestFail      = shared.TestFail
	Aborted       = shared.Aborted
	InternalError = shared.InternalError
	BadUsage      = shared.BadUsage
	NoTests       = shared.NoTests
)

// --- command constructors ---------------------------------------------------

// GetInstallCmd forwards to command.GetInstallCmd.
func GetInstallCmd(writerFn func() Writer) *cobra.Command {
	return command.GetInstallCmd(writerFn) //nolint:staticcheck // intentional forwarding during migration
}

// GetUninstallCmd returns the `pvtr uninstall` command, which removes an
// installed plugin's manifest entry and binary.
func GetUninstallCmd(writerFn func() Writer) *cobra.Command {
	return uninstallCmd(writerFn)
}

// GetListCmd forwards to command.GetListCmd.
func GetListCmd(writerFn func() Writer) *cobra.Command {
	return command.GetListCmd(writerFn) //nolint:staticcheck // intentional forwarding during migration
}

// SetListCmdFlags forwards to command.SetListCmdFlags.
func SetListCmdFlags(cmd *cobra.Command) {
	command.SetListCmdFlags(cmd) //nolint:staticcheck // intentional forwarding during migration
}

// GetSearchCmd returns the `pvtr search` command, which finds plugins
// published on grc.store by name.
func GetSearchCmd(writerFn func() Writer) *cobra.Command {
	return searchCmd(writerFn)
}

// GetPublishCmd returns the `pvtr publish` command. Its implementation has
// already been relocated into this package (see publish.go).
func GetPublishCmd(writerFn func() Writer) *cobra.Command {
	return publishCmd(writerFn)
}

// GetVerifyCmd returns the `pvtr verify` command, which checks installed
// plugin binaries against the digests recorded at install.
func GetVerifyCmd(writerFn func() Writer) *cobra.Command {
	return verifyCmd(writerFn)
}

// GetLoginCmd returns the `pvtr login` command. Its implementation has already
// been relocated into this package (see login.go).
func GetLoginCmd(writerFn func() Writer) *cobra.Command {
	return loginCmd(writerFn)
}

// GetLogoutCmd returns the `pvtr logout` command. Its implementation has already
// been relocated into this package (see login.go).
func GetLogoutCmd(writerFn func() Writer) *cobra.Command {
	return logoutCmd(writerFn)
}

// GetInfoCmd returns the `pvtr info` command, which shows a plugin's
// grc.store record next to what is installed locally.
func GetInfoCmd(writerFn func() Writer) *cobra.Command {
	return infoCmd(writerFn)
}

// GetBenchmarkCmd returns the `pvtr benchmark` command.
func GetBenchmarkCmd(writerFn func() Writer) *cobra.Command {
	return benchmarkCmd(writerFn)
}

// GetOutdatedCmd returns the `pvtr outdated` command, which compares installed
// plugins with the latest versions on grc.store.
func GetOutdatedCmd(writerFn func() Writer) *cobra.Command {
	return outdatedCmd(writerFn)
}

// GetUpdateCmd returns the `pvtr update` command, which installs the newest
// grc.store release of installed plugins.
func GetUpdateCmd(writerFn func() Writer) *cobra.Command {
	return updateCmd(writerFn)
}

// GeneratePlugin forwards to command.GeneratePlugin.
func GeneratePlugin(logger hclog.Logger) (exitCode int) {
	return command.GeneratePlugin(logger) //nolint:staticcheck // intentional forwarding during migration
}

// --- plugin execution -------------------------------------------------------

// Run executes the plugins selected by getPlugins, first running the autoinstall
// preflight: when the config sets `autoinstall: true`, any requested-but-missing
// plugins are installed from grc.store before the run, so a single `pvtr run`
// works without a separate `pvtr install` step. Folding the preflight in here
// makes "a run installs what it needs" a guarantee of the run entry point rather
// than a convention each caller must remember; it is a no-op when autoinstall is
// disabled, leaving the usual "not installed" failure.
//
// ctx bounds the preflight's hub/registry calls and the run: once it is done,
// no plugin starts, running plugins are interrupted so they revert their
// changes and stop, and the run exits Aborted. w receives install progress and
// is flushed before plugins start. logger and getPlugins drive the run loop.
//
// When plugins write results, Run first waits, until ctx is done, for any other
// run or benchmark that is writing to the same target's directory, and says so
// on w.
func Run(ctx context.Context, w Writer, logger hclog.Logger, getPlugins func() []*PluginPkg) (exitCode int) {
	if err := install.EnsureConfigLoaded(); err != nil {
		logger.Error(err.Error())
		_ = w.Flush()
		return command.BadUsage
	}
	// Announce on w rather than the logger: the shipped default loglevel is
	// error, which filters Info lines out.
	if target := config.TargetName(); target != "" {
		if _, err := fmt.Fprintf(w, "run scoped to target %q\n", target); err != nil {
			logger.Error(fmt.Sprintf("writing run target: %s", err))
			_ = w.Flush()
			return InternalError
		}
	}
	if err := ensureRequestedInstalled(ctx, w); err != nil {
		logger.Error(fmt.Sprintf("autoinstall preflight failed: %s", err))
		_ = w.Flush()
		return command.BadUsage
	}
	if err := w.Flush(); err != nil {
		logger.Error(fmt.Sprintf("flushing run output: %s", err))
		return InternalError
	}
	plugins := getPlugins()
	release, err := lockRunOutputs(ctx, w, plugins)
	if err != nil {
		logger.Error(fmt.Sprintf("interrupted before the run could start, so no plugin was started: %s", err))
		return Aborted
	}
	// RunContext returns once its plugins have stopped, also after an interrupt,
	// so nothing writes to the outputs after they are released.
	defer release()
	return command.RunContext(ctx, logger, func() []*PluginPkg { return plugins }) //nolint:staticcheck // intentional forwarding during migration
}

// GetPlugins forwards to command.GetPlugins.
func GetPlugins() []*PluginPkg {
	return command.GetPlugins()
}

// NewPluginPkg forwards to command.NewPluginPkg.
func NewPluginPkg(pluginName, version, serviceName string) *PluginPkg {
	return command.NewPluginPkg(pluginName, version, serviceName)
}

// Contains forwards to command.Contains.
func Contains(slice []*PluginPkg, search string) bool {
	return command.Contains(slice, search)
}

// GetWaiverCmd returns the `pvtr waiver` command, which accepts known findings
// until a date and checks a run's results against them.
func GetWaiverCmd(writerFn func() Writer) *cobra.Command {
	return waiverCmd(writerFn)
}
