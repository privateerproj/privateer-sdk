package harness

import (
	"fmt"
	"io"

	hclog "github.com/hashicorp/go-hclog"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/command"
)

// GetPlanCmd returns the `pvtr plan` command, which prints what pvtr run
// would evaluate for each target, without running anything.
func GetPlanCmd(writerFn func() Writer) *cobra.Command {
	return planCmd(writerFn, command.GetPlugins)
}

func planCmd(writerFn func() Writer, getPlugins func() []*PluginPkg) *cobra.Command {
	var (
		jsonOut bool
		target  string
	)
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Print what pvtr run would evaluate for each target, without running it.",
		Long: "For each target pvtr run would run, ask its plugin what the run would do and " +
			"print it: the catalogs it would evaluate, and for each requirement whether its " +
			"steps would run or, if not, the result it would get and why (not applicable to " +
			"the target's applicability, no steps in the plugin, or an invalid catalog " +
			"entry), plus the requested catalogs it would skip. No loader, step or change " +
			"runs, and nothing is written.\n\n" +
			"Exits with status 4 (bad usage) when a run would stop before evaluating " +
			"anything, such as for an applicability no requirement uses, or a plugin gives " +
			"no plan; a plugin built before plan existed needs rebuilding.",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if target != "" {
				viper.Set("target", target)
			}
			logger := hclog.New(&hclog.LoggerOptions{
				Level:  hclog.LevelFromString(viper.GetString("loglevel")),
				Output: cmd.ErrOrStderr(),
			})
			plans, code := command.PlanTargets(logger, getPlugins)
			w := writerFn()
			var out io.Writer = w
			if jsonOut {
				out = cmd.OutOrStdout()
			}
			if code == NoTests {
				return &ExitCodeError{Code: code, Err: fmt.Errorf("no targets to plan")}
			}
			if plans != nil {
				var err error
				if jsonOut {
					err = command.WriteTargetPlansJSON(out, plans)
				} else {
					err = command.WriteTargetPlansText(out, plans)
				}
				_ = w.Flush()
				if err != nil {
					return fmt.Errorf("writing the plans: %w", err)
				}
			}
			if code != TestPass {
				return &ExitCodeError{Code: code, Err: fmt.Errorf("a run would stop, or a plugin gave no plan; see above")}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the plans as JSON")
	cmd.Flags().StringVar(&target, "target", "", "Only plan this target")
	return cmd
}
