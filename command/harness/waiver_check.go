package harness

import (
	"fmt"
	"io"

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
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "check [directory]",
		Short: "Fail only on findings that no waiver covers.",
		Long: "Apply the waivers to the results of a run.\n\n" +
			"Exit status: 0 when every finding is waived; 1 when a finding is unwaived, its waiver has " +
			"expired, or a target was left corrupted; 3 when the results or the waiver file cannot be " +
			"read; 4 for a usage error.\n\n" +
			"Results are read from the given directory, else write-directory in the config, else ./" +
			defaultResultsDirectory + ". Use a directory that holds one run.",
		Example: "  pvtr waiver check\n" +
			"  pvtr waiver check ci-results --fail-on needs-review\n" +
			"  pvtr waiver check --json",
		Args:         waiverArgs(cobra.MaximumNArgs(1)),
		SilenceUsage: true,
		RunE: waiverRun(writerFn, func(cmd *cobra.Command, args []string, out io.Writer) error {
			path, _ := cmd.Flags().GetString("file")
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
			outcome, err := waiver.Apply(report, file, waiver.Options{Level: waiver.Level(level), Now: waiverNow()})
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
			return waiverVerdict(outcome)
		}),
	}
	flags := cmd.Flags()
	flags.StringVar(&target, "target", "", "Only check this target")
	flags.StringVar(&level, "fail-on", string(waiver.LevelFailed), "Which results need a waiver: failed, or needs-review")
	flags.BoolVar(&asJSON, "json", false, "Print the outcome as JSON")
	setWaiverUsageErrors(cmd)
	return cmd
}

// waiverVerdict is the error a check ends with, or nil when it passes.
func waiverVerdict(outcome waiver.Outcome) error {
	if outcome.Passed() {
		return nil
	}
	return &ExitCodeError{Code: TestFail, Err: fmt.Errorf("check failed: %d unwaived, %d expired, %d blocked",
		outcome.Unwaived, outcome.Expired, len(outcome.Blockers))}
}
