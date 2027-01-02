package harness

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

func waiverRemoveCmd(writerFn func() Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:          "remove <id>...",
		Short:        "Remove waivers by ID.",
		Args:         waiverArgs(cobra.MinimumNArgs(1)),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, args []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
			file, err := waiver.Load(path)
			if err != nil {
				return waiverFailure(err)
			}
			if err := file.Remove(args...); err != nil {
				return waiverUsage("%w in %s", err, path)
			}
			if err := file.Save(path); err != nil {
				return waiverFailure(err)
			}
			_, _ = fmt.Fprintf(out, "Removed %s from %s\n", waiver.Printable(strings.Join(args, ", ")), path)
			return nil
		}),
	}
	setWaiverUsageErrors(cmd)
	return cmd
}

func waiverPruneCmd(writerFn func() Writer) *cobra.Command {
	var dryRun bool
	cmd := &cobra.Command{
		Use:          "prune",
		Short:        "Remove expired waivers.",
		Args:         waiverArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, _ []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
			file, err := waiver.Load(path)
			if err != nil {
				return waiverFailure(err)
			}
			pruned := file.Prune(waiverNow())
			if len(pruned) == 0 {
				_, _ = fmt.Fprintln(out, "No expired waivers")
				return nil
			}
			verb := "Removed"
			if dryRun {
				verb = "Would remove"
			} else if err := file.Save(path); err != nil {
				return waiverFailure(err)
			}
			for _, w := range pruned {
				_, _ = fmt.Fprintf(out, "%s %s: %s on %s expired %s\n", verb, waiver.Printable(w.ID),
					waiver.Printable(w.Control), waiver.Printable(w.Target), waiver.Printable(w.Expires))
			}
			return nil
		}),
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Show what would be removed")
	setWaiverUsageErrors(cmd)
	return cmd
}
