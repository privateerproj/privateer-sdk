package harness

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
	"github.com/privateerproj/privateer-sdk/results"
)

// defaultResultsDirectory is run's default --write-directory.
const defaultResultsDirectory = "evaluation_results"

// waiverResults reads the run to apply waivers to: the directory argument when
// given, else write-directory from the config, else run's default.
func waiverResults(args []string, target string) (results.Report, error) {
	dir := viper.GetString("write-directory")
	if len(args) > 0 {
		dir = args[0]
	}
	if dir == "" {
		dir = defaultResultsDirectory
	}
	// A target that cannot be parsed is in the report as well as in the error.
	// The check must not run on part of a run, so the error wins.
	report, err := results.Summarize(dir, target)
	if err != nil {
		return report, waiverFailure(err)
	}
	return report, nil
}

func waiverCheckCmd(writerFn func() Writer) *cobra.Command {
	var target, level string
	var maxDays, warnDays int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check [directory]",
		Short: "Fail only on findings that no waiver covers.",
		Long: "Apply the waivers to the results of a run.\n\n" +
			"Exit status: 0 when every finding is waived; 1 when a finding is unwaived, its waiver has " +
			"expired, a target was left corrupted, or a waiver runs longer than --max-days; 3 when the " +
			"results or the waiver file cannot be read; 4 for a usage error.\n\n" +
			"Results are read from the given directory, else write-directory in the config, else ./" +
			defaultResultsDirectory + ". Use a directory that holds one run.",
		Example: "  pvtr waiver check\n" +
			"  pvtr waiver check ci-results --fail-on needs-review\n" +
			"  pvtr waiver check --max-days 90 --json",
		Args:         waiverArgs(cobra.MaximumNArgs(1)),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, args []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
			if maxDays < 0 || warnDays < 0 {
				return waiverUsage("--max-days and --warn-days must not be negative")
			}
			// An explicit --file that is missing is a mistake, not "no waivers".
			load := waiver.LoadOptional
			if cmd.Flags().Changed("file") {
				load = waiver.Load
			}
			file, err := load(path)
			if err != nil {
				return waiverFailure(err)
			}
			report, err := waiverResults(args, target)
			if err != nil {
				return err
			}
			now := waiverNow()
			outcome, err := waiver.Apply(report, file, waiver.Options{
				Level: waiver.Level(level), Now: now, WarnWithin: time.Duration(warnDays) * 24 * time.Hour,
			})
			if err != nil {
				return waiverUsage("--fail-on: %w", err)
			}
			if asJSON {
				err = waiverJSON(out, outcome)
			} else {
				err = outcome.WriteText(out)
			}
			if err != nil {
				return waiverFailure(err)
			}
			return waiverVerdict(outcome, file.TooLong(now, maxDays), maxDays)
		}),
	}
	flags := cmd.Flags()
	flags.StringVar(&target, "target", "", "Only check this target")
	flags.StringVar(&level, "fail-on", string(waiver.LevelFailed), "Which results need a waiver: failed, or needs-review")
	flags.IntVar(&maxDays, "max-days", 0, "Fail when a waiver runs more than this many days from today (0: no limit)")
	flags.IntVar(&warnDays, "warn-days", 14, "Warn about waivers in use that expire within this many days")
	flags.BoolVar(&asJSON, "json", false, "Print the outcome as JSON")
	setWaiverUsageErrors(cmd)
	return cmd
}

// waiverVerdict is the error a check ends with, or nil when it passes.
func waiverVerdict(outcome waiver.Outcome, tooLong []waiver.Waiver, maxDays int) error {
	var reasons []string
	if !outcome.Passed() {
		reasons = append(reasons, fmt.Sprintf("%d unwaived, %d expired, %d blocked",
			outcome.Unwaived, outcome.Expired, len(outcome.Blockers)))
	}
	if len(tooLong) > 0 {
		ids := make([]string, len(tooLong))
		for i, w := range tooLong {
			ids[i] = waiver.Printable(w.ID)
		}
		reasons = append(reasons, fmt.Sprintf("waivers run longer than --max-days %d: %s", maxDays, strings.Join(ids, ", ")))
	}
	if len(reasons) == 0 {
		return nil
	}
	return &ExitCodeError{Code: TestFail, Err: fmt.Errorf("check failed: %s", strings.Join(reasons, "; "))}
}
