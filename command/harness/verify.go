package harness

import (
	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/command"
)

// verifyCmd returns `pvtr verify`, which re-checks installed plugin binaries
// (or cached control catalogs with --catalogs) without running them.
func verifyCmd(writerFn func() Writer) *cobra.Command {
	var opts command.VerifyOptions

	cmd := &cobra.Command{
		Use:   "verify [<plugin-or-catalog>[@<version>]...]",
		Short: "Check installed plugin binaries or cached catalogs against their recorded digests.",
		Long: "Check every installed plugin (or only the ones named) with the check pvtr run makes just " +
			"before it starts one: the binary must be on disk and match the sha256 digest recorded in " +
			"plugins.json at install. With require-signed-plugins on, unsigned installs and installs " +
			"without a recorded digest are refused as well. verify also requires each binary to be " +
			"inside binaries-path, symlinks included, which pvtr run does not check. Nothing is run or " +
			"changed.\n\n" +
			"Pass --catalogs to check cached control catalogs under binaries-path/catalogs against the " +
			".sha256 sidecar files recorded at install.\n\n" +
			"Use it as a CI step before pvtr run to fail early on a modified or missing plugin or " +
			"catalog. It exits non-zero when any checked entry is modified, missing, refused or cannot " +
			"be checked. An entry cached by an older pvtr has no recorded digest; it is reported as " +
			"unrecorded and does not fail the check unless require-signed-plugins is on.\n\n" +
			"The digests live alongside the binaries and catalogs, so this catches accidental or " +
			"out-of-band changes, not someone who can also rewrite binaries-path. Keep binaries-path " +
			"writable only by the user running pvtr.",
		Example: "  pvtr verify\n" +
			"  pvtr verify openssf/github-repo\n" +
			"  pvtr verify openssf/github-repo@0.33.2 --json\n" +
			"  pvtr verify --catalogs\n" +
			"  pvtr verify --catalogs openssf/osps-baseline@v2026.08.26 --json\n" +
			"  pvtr verify --require-signed-plugins",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			w := writerFn()
			defer func() { _ = w.Flush() }()
			opts.Plugins = args
			return command.VerifyInstalledPlugins(w, opts)
		},
	}
	cmd.Flags().BoolVar(&opts.Catalogs, "catalogs", false, "Check cached control catalogs instead of plugin binaries")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Print the results as JSON")
	return cmd
}
