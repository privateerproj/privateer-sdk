package harness

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// outdatedCmd returns `pvtr outdated` — compares installed plugins with the
// latest versions grc.store publishes, without changing anything.
func outdatedCmd(writerFn func() Writer) *cobra.Command {
	var opts install.OutdatedOptions

	cmd := &cobra.Command{
		Use:   "outdated [<namespace>/<plugin_id>...]",
		Short: "Show installed plugins that have a newer version on grc.store.",
		Long: "Compare the newest grc.store-installed version of each installed plugin (or only the " +
			"ones named) with the latest version grc.store publishes, and print the install command " +
			"for each update. Nothing is installed or changed.\n\n" +
			"When a plugin has both grc.store and GitHub Releases installs, the newest grc.store " +
			"version is checked. It also flags a plugin whose signer identity on grc.store no " +
			"longer matches the identity pinned at first install (install keeps enforcing the pinned " +
			"identity), and an installed version that is no longer published. Plugins installed " +
			"only with --local or from GitHub Releases (with no grc.store coordinate) are listed " +
			"at their latest installed version and not checked.\n\n" +
			"Exit status: 0 when the check completes, 1 when --exit-code is set and an update is " +
			"available, 3 when a plugin could not be checked on grc.store, the manifest cannot be " +
			"read, or output cannot be written or flushed, and 4 for a usage error such as naming a plugin that is not installed or an " +
			"unreadable config.",
		Example: "  pvtr outdated\n" +
			"  pvtr outdated openssf/github-repo\n" +
			"  pvtr outdated --json\n" +
			"  pvtr outdated --exit-code   # exit 1 when an update is available",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			opts.Plugins = args
			err := install.Outdated(cmd.Context(), w, opts)
			if flushErr := w.Flush(); flushErr != nil && err == nil {
				err = fmt.Errorf("flushing output: %w", flushErr)
			}
			return outdatedExitError(err)
		},
	}
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the comparison as JSON")
	cmd.Flags().BoolVar(&opts.ExitCode, "exit-code", false, "Exit with status 1 when any plugin has an update available")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &ExitCodeError{Code: BadUsage, Err: err}
	})
	return cmd
}

// outdatedExitError gives each outcome of install.Outdated its own exit code
// from the shared set, so a script can tell them apart: TestFail for updates
// available, InternalError when a plugin could not be checked or the manifest
// cannot be read, and BadUsage for a plugin that is not installed or an active
// config that could not be read. A failed lookup outranks updates found in the
// same run, as in MergeExitCode.
func outdatedExitError(err error) error {
	if err == nil {
		return nil
	}
	code := InternalError
	switch {
	case errors.Is(err, install.ErrHubLookup):
		code = InternalError
	case errors.Is(err, install.ErrNotInstalled), errors.Is(err, install.ErrConfigUnreadable):
		code = BadUsage
	case errors.Is(err, install.ErrUpdatesAvailable):
		code = TestFail
	}
	return &ExitCodeError{Code: code, Err: err}
}
