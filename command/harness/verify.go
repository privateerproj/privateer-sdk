package harness

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/command"
)

// verifyCmd returns `pvtr verify`, which re-checks installed plugin binaries
// against plugins.json without running them.
func verifyCmd(writerFn func() Writer) *cobra.Command {
	var opts command.VerifyOptions

	cmd := &cobra.Command{
		Use:   "verify [<plugin>[@<version>]...]",
		Short: "Check installed plugin binaries against the digests recorded at install.",
		Long: "Check every installed plugin (or only the ones named) with the check pvtr run makes just " +
			"before it starts one: the binary must be on disk and match the sha256 digest recorded in " +
			"plugins.json at install. With require-signed-plugins on, unsigned installs and installs " +
			"without a recorded digest are refused as well. verify also requires each binary to be " +
			"inside binaries-path, symlinks included, which pvtr run does not check. Nothing is run or " +
			"changed.\n\n" +
			"Use it as a CI step before pvtr run to fail early on a modified or missing plugin. It exits " +
			"non-zero when any plugin is modified, missing, refused or cannot be checked. A plugin " +
			"installed by an older pvtr has no recorded digest; it is reported as unrecorded and does " +
			"not fail the check unless require-signed-plugins is on.\n\n" +
			"The digests are read from plugins.json next to the binaries, so this catches accidental or " +
			"out-of-band changes to a binary, not someone who can also rewrite plugins.json. Keep " +
			"binaries-path writable only by the user running pvtr.",
		Example: "  pvtr verify\n" +
			"  pvtr verify openssf/github-repo\n" +
			"  pvtr verify openssf/github-repo@0.33.2 --json\n" +
			"  pvtr verify --require-signed-plugins",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			opts.Plugins = args
			err := command.VerifyInstalledPlugins(w, opts)
			if flushErr := w.Flush(); flushErr != nil && err == nil {
				return &ExitCodeError{Code: InternalError, Err: fmt.Errorf("flushing output: %w", flushErr)}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the results as JSON")
	return cmd
}
