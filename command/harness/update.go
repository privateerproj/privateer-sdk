package harness

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// updateCmd returns `pvtr update` — installs the newest grc.store release of
// installed plugins.
func updateCmd(writerFn func() Writer) *cobra.Command {
	var opts install.UpdateOptions

	cmd := &cobra.Command{
		Use:   "update [<namespace>/<plugin_id>...]",
		Short: "Install the newest grc.store release of installed plugins.",
		Long: "Install the newest release grc.store publishes for each installed plugin (or only the " +
			"ones named) that has one. What counts as out of date is the same as for pvtr outdated.\n\n" +
			"Each release is installed the way pvtr install installs it: the signature, digest chain " +
			"and the signer identity pinned at first install are all verified. A plugin whose signer " +
			"identity declared on grc.store no longer matches the pinned one is not attempted: " +
			"pvtr install still checks such a release against the pin, and update leaves that to " +
			"you. Verify the rotation with the publisher before re-pinning. Plugins installed with " +
			"--local, GitHub Releases installs and plugins no longer on grc.store are skipped. One " +
			"plugin failing does not stop the others.\n\n" +
			"The old versions stay installed unless --prune is set. --prune removes the versions an " +
			"update replaced, but keeps any version a target in the config pins with its version " +
			"key, since pvtr run keeps using a pinned version. Only the active config is read for " +
			"pins (--config, else ./config.yml, else ~/.privateer/config.yml); versions pinned in " +
			"other config files are not seen, so pass each one with --config or prune by hand. " +
			"update refuses to run when the active config cannot be read. Targets that pin an " +
			"older version are listed after the update.\n\n" +
			"Exit status: 0 when every plugin is updated or needs nothing, 3 when a plugin could " +
			"not be checked, installed or pruned (including a changed signer identity) or the " +
			"manifest cannot be read, or the report cannot be written or flushed. Exit status 4 " +
			"indicates a usage error such as naming a plugin that is not " +
			"installed or an unreadable config.",
		Example: "  pvtr update\n" +
			"  pvtr update openssf/github-repo\n" +
			"  pvtr update --dry-run --prune   # show what would change\n" +
			"  pvtr update --prune\n" +
			"  pvtr update --json",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			opts.Plugins = args
			err := install.Update(cmd.Context(), w, opts)
			if flushErr := w.Flush(); flushErr != nil {
				err = errors.Join(err, fmt.Errorf("flushing update output: %w", flushErr))
			}
			return updateExitError(err)
		},
	}
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "Show what would be installed and pruned without changing anything")
	cmd.Flags().BoolVar(&opts.Prune, "prune", false, "Remove the versions an update replaced, except versions the config pins")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the results as JSON")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &ExitCodeError{Code: BadUsage, Err: err}
	})
	return cmd
}

// updateExitError gives each outcome of install.Update an exit code from the
// shared set: BadUsage for a plugin that is not installed or an active config
// that could not be read, and InternalError for anything that could not be
// done (a lookup, install or prune that failed, a changed signer identity, or
// an unreadable manifest).
func updateExitError(err error) error {
	if err == nil {
		return nil
	}
	code := InternalError
	if errors.Is(err, install.ErrNotInstalled) || errors.Is(err, install.ErrConfigUnreadable) {
		code = BadUsage
	}
	return &ExitCodeError{Code: code, Err: err}
}
