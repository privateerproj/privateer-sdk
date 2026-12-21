package harness

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/install"
)

// searchCmd returns `pvtr search`, which finds plugins published on
// grc.store by name.
func searchCmd(writerFn func() Writer) *cobra.Command {
	var opts install.SearchOptions

	cmd := &cobra.Command{
		Use:   "search [<term>...]",
		Short: "Find plugins published on grc.store by name.",
		Long: "List the plugins grc.store publishes whose <namespace>/<plugin_id> contains every term, " +
			"ignoring case, with each plugin's latest version, whether that release is signed, and the " +
			"versions you have installed. Exact and prefix matches on the plugin id are listed first. " +
			"With no terms, every published plugin is listed.\n\n" +
			"Presence on grc.store is discovery, not curation: install still verifies each plugin's " +
			"signature. Use pvtr info <plugin> to see a plugin's releases and signer before installing.\n\n" +
			"Exit status: 0 when the search completes, including when no plugins match; 3 when the " +
			"hub lookup fails, the manifest cannot be read, or output cannot be written or flushed; " +
			"and 4 for an unreadable config or invalid flag.",
		Example: "  pvtr search github\n" +
			"  pvtr search openssf repo\n" +
			"  pvtr search --signed --json",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			w := writerFn()
			defer func() {
				flushErr := w.Flush()
				if err == nil {
					err = flushErr
				}
				err = searchExitError(err)
			}()
			opts.Terms = args
			return install.Search(cmd.Context(), w, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.SignedOnly, "signed", false, "Only list plugins whose latest release is signed")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the results as JSON")
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &ExitCodeError{Code: BadUsage, Err: err}
	})
	return cmd
}

// searchExitError maps configuration and operational failures to their exit codes.
func searchExitError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, install.ErrConfigUnreadable) {
		return &ExitCodeError{Code: BadUsage, Err: err}
	}
	return &ExitCodeError{Code: InternalError, Err: err}
}
