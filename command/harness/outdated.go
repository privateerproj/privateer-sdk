package harness

import (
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
		Long: "Compare the latest installed version of each installed plugin (or only the ones named) " +
			"with the latest version grc.store publishes, and print the install command for each " +
			"update. Nothing is installed or changed.\n\n" +
			"It also flags a plugin whose signer identity on grc.store no longer matches the identity " +
			"pinned at first install (install will refuse that update), and an installed version that " +
			"is no longer published. Plugins installed with --local are listed but not checked.",
		Example: "  pvtr outdated\n" +
			"  pvtr outdated openssf/github-repo\n" +
			"  pvtr outdated --json\n" +
			"  pvtr outdated --exit-code   # exit 1 when an update is available",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			defer func() { _ = w.Flush() }()
			opts.Plugins = args
			return install.Outdated(cmd.Context(), w, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the comparison as JSON")
	cmd.Flags().BoolVar(&opts.ExitCode, "exit-code", false, "Exit with status 1 when any plugin has an update available")
	return cmd
}
