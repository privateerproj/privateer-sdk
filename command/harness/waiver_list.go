package harness

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

func waiverListCmd(writerFn func() Writer) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:          "list",
		Short:        "List waivers and when they expire.",
		Args:         waiverArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, _ []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
			file, err := waiver.LoadOptional(path)
			if err != nil {
				return waiverFailure(err)
			}
			if asJSON {
				return waiverJSON(out, file.Waivers)
			}
			if len(file.Waivers) == 0 {
				_, _ = fmt.Fprintf(out, "No waivers in %s\n", path)
				return nil
			}
			now := waiverNow()
			table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(table, "ID\tTARGET\tCONTROL\tEXPIRES\tSTATE\tREASON")
			for _, w := range file.Waivers {
				state := "active"
				if w.Expired(now) {
					state = string(waiver.Expired)
				}
				control := w.Control
				if w.Requirement != "" {
					control += " (" + w.Requirement + ")"
				}
				_, _ = fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\n", waiver.Printable(w.ID), waiver.Printable(w.Target),
					waiver.Printable(control), w.Expires, state, waiver.Printable(w.Reason))
			}
			return table.Flush()
		}),
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print the waivers as JSON")
	setWaiverUsageErrors(cmd)
	return cmd
}
