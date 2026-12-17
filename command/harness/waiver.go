package harness

import (
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/waiver"
)

// waiverNow is replaced in tests.
var waiverNow = time.Now

// waiverCmd returns `pvtr waiver`, the commands that manage a waiver file and
// check a run's results against it.
func waiverCmd(writerFn func() Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "waiver",
		Short: "Accept known findings, with a reason and an expiry date.",
		Long: "Accept known findings for a limited time, so a CI job fails only on the rest.\n\n" +
			"Waivers are kept in a YAML file, ./" + waiver.DefaultFile + " unless --file says otherwise. " +
			"Commit it, so that accepting a finding is reviewed like any other change. A waiver never " +
			"changes the results a run writes.",
		Args: waiverArgs(cobra.NoArgs),
	}
	cmd.PersistentFlags().StringP("file", "f", waiver.DefaultFile, "Waiver file")
	cmd.AddCommand(waiverAddCmd(writerFn), waiverListCmd(writerFn), waiverRemoveCmd(writerFn), waiverPruneCmd(writerFn),
		waiverCheckCmd(writerFn), waiverBaselineCmd(writerFn))
	setWaiverUsageErrors(cmd)
	return cmd
}

// setWaiverUsageErrors gives a flag mistake the usage exit code, on cmd and
// every command under it.
func setWaiverUsageErrors(cmd *cobra.Command) {
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &ExitCodeError{Code: BadUsage, Err: err}
	})
}

// waiverArgs is validate with the usage exit code.
func waiverArgs(validate cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := validate(cmd, args); err != nil {
			return &ExitCodeError{Code: BadUsage, Err: err}
		}
		return nil
	}
}

func waiverUsage(format string, args ...any) error {
	return &ExitCodeError{Code: BadUsage, Err: fmt.Errorf(format, args...)}
}

// waiverFailure is for a file or results that cannot be read or written, which
// a script has to be able to tell from a finding.
func waiverFailure(err error) error {
	return &ExitCodeError{Code: InternalError, Err: err}
}

// waiverRun gives a command its writer and flushes it.
func waiverRun(writerFn func() Writer, run func(cmd *cobra.Command, args []string, out io.Writer) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		w := writerFn()
		defer func() { _ = w.Flush() }()
		return run(cmd, args, w)
	}
}

func waiverJSON(w io.Writer, value any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return waiverFailure(fmt.Errorf("writing JSON: %w", err))
	}
	return nil
}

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
