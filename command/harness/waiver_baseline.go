package harness

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

func waiverBaselineCmd(writerFn func() Writer) *cobra.Command {
	var opts waiver.BaselineOptions
	var target, level string
	var days int
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "baseline [directory]",
		Short: "Waive every finding of a run that is not waived yet.",
		Long: "Add a waiver for every unwaived finding of a run, so a project that already has failures " +
			"can start failing on new ones. Review the file before committing it.\n\n" +
			"With --per-requirement each failing requirement gets its own waiver, so a requirement that " +
			"starts failing later in the same control is still reported. Expired waivers are not renewed, " +
			"and nothing is added when part of the run is unreadable or a target was left corrupted.",
		Example: "  pvtr waiver baseline --reason \"existing findings\" --days 90 --dry-run\n" +
			"  pvtr waiver baseline --reason \"existing findings\" --days 90 --per-requirement",
		Args:         waiverArgs(cobra.MaximumNArgs(1)),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, args []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
			if strings.TrimSpace(opts.Reason) == "" {
				return waiverUsage("--reason is required")
			}
			if days < 1 {
				return waiverUsage("--days is required and must be at least 1")
			}
			now := waiverNow()
			options := opts
			options.Expires = waiver.ExpiresAfter(now, days)

			file, err := waiver.LoadOptional(path)
			if err != nil {
				return waiverFailure(err)
			}
			report, err := waiverResults(args, target)
			if err != nil {
				return err
			}
			outcome, err := waiver.Apply(report, file, waiver.Options{Level: waiver.Level(level), Now: now})
			if err != nil {
				return waiverUsage("--fail-on: %w", err)
			}
			added, err := waiver.Baseline(outcome, &file, options, now)
			if err != nil {
				return waiverFailure(err)
			}
			if len(added) == 0 {
				_, _ = fmt.Fprintf(out, "Nothing to add: %d waived, %d expired\n", outcome.Waived, outcome.Expired)
				return nil
			}
			for _, w := range added {
				scope := w.Control
				if w.Requirement != "" {
					scope += " (" + w.Requirement + ")"
				}
				_, _ = fmt.Fprintf(out, "%s  %s  %s\n", w.ID, waiver.Printable(w.Target), waiver.Printable(scope))
			}
			verb := "Added"
			if dryRun {
				verb = "Would add"
			} else if err := file.Save(path); err != nil {
				return waiverFailure(err)
			}
			_, _ = fmt.Fprintf(out, "%s %d to %s, expiring %s\n", verb, len(added), path, options.Expires)
			return nil
		}),
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.Reason, "reason", "", "Why the findings are accepted")
	flags.StringVar(&opts.Owner, "owner", "", "Who is responsible for them")
	flags.IntVar(&days, "days", 0, "Expire this many days from today")
	flags.BoolVar(&opts.PerRequirement, "per-requirement", false, "One waiver per failing requirement")
	flags.StringVar(&target, "target", "", "Only take a baseline of this target")
	flags.StringVar(&level, "fail-on", string(waiver.LevelFailed), "Which results need a waiver: failed, or needs-review")
	flags.BoolVar(&dryRun, "dry-run", false, "Show what would be added")
	setWaiverUsageErrors(cmd)
	return cmd
}
