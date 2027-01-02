package harness

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// infoCmd returns `pvtr info`, which shows a plugin's grc.store record next
// to what is installed locally, without changing anything.
func infoCmd(writerFn func() Writer) *cobra.Command {
	var opts install.InfoOptions

	cmd := &cobra.Command{
		Use:   "info <namespace>/<plugin_id>",
		Short: "Show a plugin's grc.store releases and signer next to what is installed.",
		Long: "Show what grc.store publishes for a plugin: its latest version, every release and whether " +
			"it is signed, and the signer identity the hub declares. Next to that, show the installed " +
			"versions, the signer identity pinned at first install and whether it still matches the hub, " +
			"and the install command when an update is available. Nothing is installed or changed.\n\n" +
			"Use it before installing a plugin to see who signs it, or afterwards to check an install " +
			"against the hub.\n\n" +
			"Exit status: 0 when the hub publishes the plugin, 1 when it does not (the report is still " +
			"printed), 3 when the hub cannot be reached or answers with an error, or the manifest cannot " +
			"be read or output cannot be written or flushed, and 4 for a usage error such as a malformed coordinate, one with a version, or " +
			"an unreadable config.",
		Example: "  pvtr info openssf/github-repo\n" +
			"  pvtr info openssf/github-repo --json",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(1)(cmd, args); err != nil {
				return &ExitCodeError{Code: BadUsage, Err: err}
			}
			return nil
		},
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			err := install.Info(cmd.Context(), w, args[0], opts)
			if flushErr := w.Flush(); flushErr != nil && err == nil {
				err = fmt.Errorf("flushing output: %w", flushErr)
			}
			return infoExitError(err)
		},
	}
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the plugin's details as JSON")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &ExitCodeError{Code: BadUsage, Err: err}
	})
	return cmd
}

// infoExitError gives each outcome of install.Info its own exit code from the
// shared set, as outdatedExitError does, so a script can tell them apart:
// TestFail when the hub does not publish the plugin, BadUsage for a bad
// argument or an active config that could not be read, and InternalError for
// anything else, such as a hub that cannot be reached or a manifest that cannot
// be read.
func infoExitError(err error) error {
	if err == nil {
		return nil
	}
	code := InternalError
	switch {
	case errors.Is(err, install.ErrInvalidArgument), errors.Is(err, install.ErrConfigUnreadable):
		code = BadUsage
	case errors.Is(err, install.ErrNotPublished):
		code = TestFail
	}
	return &ExitCodeError{Code: code, Err: err}
}
