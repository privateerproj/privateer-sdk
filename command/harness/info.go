package harness

import (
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
			"against the hub. It exits non-zero when the hub has no such plugin.",
		Example: "  pvtr info openssf/github-repo\n" +
			"  pvtr info openssf/github-repo --json",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			defer func() { _ = w.Flush() }()
			return install.Info(cmd.Context(), w, args[0], opts)
		},
	}
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the plugin's details as JSON")
	return cmd
}
