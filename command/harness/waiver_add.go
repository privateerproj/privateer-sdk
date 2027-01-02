package harness

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

func waiverAddCmd(writerFn func() Writer) *cobra.Command {
	var entry waiver.Waiver
	var days int
	cmd := &cobra.Command{
		Use:   "add",
		Short: "Add a waiver.",
		Long: "Add a waiver for a control, or for one of its requirements. Every waiver needs a " +
			"reason and ends: give --expires or --days.",
		Example: "  pvtr waiver add --target my-repo --control OSPS-AC-01 --reason \"tracked in #12\" --days 30\n" +
			"  pvtr waiver add --target '*' --control OSPS-QA-02 --requirement OSPS-QA-02.01 \\\n" +
			"    --reason \"no releases yet\" --expires 2027-01-31 --owner @alice",
		Args:         waiverArgs(cobra.NoArgs),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, _ []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
			now := waiverNow()
			// The command can run more than once in a process, so work on a copy
			// of what the flags set.
			added := entry
			switch {
			case cmd.Flags().Changed("days") == cmd.Flags().Changed("expires"):
				return waiverUsage("give exactly one of --expires or --days")
			case cmd.Flags().Changed("days"):
				if days < 1 {
					return waiverUsage("--days must be at least 1")
				}
				added.Expires = waiver.ExpiresAfter(now, days)
			}
			file, err := waiver.LoadOptional(path)
			if err != nil {
				return waiverFailure(err)
			}
			added, err = file.Add(added, now)
			if err != nil {
				return waiverUsage("%w", err)
			}
			if err := file.Save(path); err != nil {
				return waiverFailure(err)
			}
			_, _ = fmt.Fprintf(out, "Added %s to %s: %s on %s until %s\n", waiver.Printable(added.ID), path,
				waiver.Printable(added.Control), waiver.Printable(added.Target), added.Expires)
			return nil
		}),
	}
	flags := cmd.Flags()
	flags.StringVar(&entry.Target, "target", "", "Target the waiver applies to, or '*' for every target")
	flags.StringVar(&entry.Catalog, "catalog", "", "Only waive the control in this catalog")
	flags.StringVar(&entry.Control, "control", "", "Control ID to waive")
	flags.StringVar(&entry.Requirement, "requirement", "", "Only waive this assessment requirement of the control")
	flags.StringVar(&entry.Reason, "reason", "", "Why the finding is accepted")
	flags.StringVar(&entry.Owner, "owner", "", "Who is responsible for it")
	flags.StringVar(&entry.ID, "id", "", "ID for the waiver (default: the next W-<n>)")
	flags.StringVar(&entry.Expires, "expires", "", "Last day the waiver applies, as YYYY-MM-DD (UTC)")
	flags.IntVar(&days, "days", 0, "Expire this many days from today")
	setWaiverUsageErrors(cmd)
	return cmd
}
