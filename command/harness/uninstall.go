package harness

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// uninstallCmd returns `pvtr uninstall` — removes an installed plugin's
// manifest entry and binary. It is also how a user accepts a publisher's new
// signer identity: install enforces the identity pinned at first install, and
// removing the last installed version drops that pin.
func uninstallCmd(writerFn func() Writer) *cobra.Command {
	var opts install.UninstallOptions

	cmd := &cobra.Command{
		Use:   "uninstall <namespace>/<plugin_id>[@<version>]",
		Short: "Remove an installed plugin.",
		Long: "Remove an installed plugin: its entry in plugins.json and its binary, plus any " +
			"directories that leaves empty. Name the plugin as `pvtr list` shows it (the grc.store " +
			"coordinate, or local/<binary> for a --local install). Add @<version> to remove one " +
			"version; a plugin with several versions installed needs @<version> or --all. Cached " +
			"control catalogs are kept, since other plugins may use them.\n\n" +
			"Removing the last installed version also removes the signer identity pinned at first " +
			"install, so the next install trusts the identity grc.store reports. That is how to " +
			"accept a publisher's new signing identity.",
		Example: "  pvtr uninstall openssf/github-repo\n" +
			"  pvtr uninstall openssf/github-repo@0.2.0\n" +
			"  pvtr uninstall openssf/github-repo --all --dry-run\n" +
			"  pvtr uninstall local/my-plugin",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			err := install.UninstallContext(cmd.Context(), w, args[0], opts)
			if flushErr := w.Flush(); flushErr != nil && err == nil {
				return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("flushing output: %w", flushErr)}
			}
			// A plugin that is not installed is a usage error, as it is
			// for outdated and update.
			if errors.Is(err, install.ErrNotInstalled) {
				return &ExitCodeError{Code: BadUsage, Err: err}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&opts.All, "all", false, "Remove every installed version when no @<version> is given")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Show what would be removed without removing anything")
	return cmd
}
