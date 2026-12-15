package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// Plugin represents a Privateer plugin instance.
type Plugin struct{}

// ActiveEvaluationOrchestrator is the currently active evaluation orchestrator.
var ActiveEvaluationOrchestrator *pluginkit.EvaluationOrchestrator

// Start will be called by Privateer via gRPC.
func (p *Plugin) Start() (int, error) {
	err := ActiveEvaluationOrchestrator.Mobilize()
	return pluginkit.ExitCodeFor(ActiveEvaluationOrchestrator, err), err
}

// NewPluginCommands creates a new cobra command for the plugin with version and orchestrator support.
func NewPluginCommands(pluginName, buildVersion, buildGitCommitHash, buildTime string, orchestrator *pluginkit.EvaluationOrchestrator) *cobra.Command {

	ActiveEvaluationOrchestrator = orchestrator

	runCmd := runCommand(pluginName)

	runCmd.AddCommand(debugCommand())

	runCmd.AddCommand(publishManifestCommand())

	runCmd.AddCommand(planCommand())

	runCmd.AddCommand(
		versionCommand(buildVersion, buildGitCommitHash, buildTime))

	SetBase(runCmd)
	SetRunFlags(runCmd)
	return runCmd
}

func runCommand(pluginName string) *cobra.Command {
	return &cobra.Command{
		Use:   pluginName,
		Short: fmt.Sprintf("Test suite for %s.", pluginName),
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			ReadConfig()
		},
		Run: func(cmd *cobra.Command, args []string) {
			// Serve plugin
			plugin := &Plugin{}
			serveOpts := &shared.ServeOpts{
				Plugin: plugin,
			}

			shared.Serve(pluginName, serveOpts)
		},
	}
}

func debugCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "debug",
		Short: "Run the Plugin in debug mode",
		Run: func(cmd *cobra.Command, args []string) {
			cmd.Print("Running in debug mode\n")
			err := ActiveEvaluationOrchestrator.Mobilize()
			if err != nil {
				cmd.Println(err)
			}
		},
	}
}

// publishManifestCommand emits the plugin's grc.store publish manifest
// (coordinate + evaluated catalogs) as JSON on stdout. It reads from the active
// orchestrator, which the plugin author populated at construction time — so it
// works without config or mobilization, the same way `version` does. `pvtr
// publish` execs this on the built binary and parses stdout.
// PlanCommand is the name of the plugin subcommand that prints a plan of the
// run instead of running it.
const PlanCommand = "plan"

// errRunWouldStop is returned by the plan subcommand when the run it plans
// would stop before evaluating anything. The plan has said why, so the
// command prints nothing more.
var errRunWouldStop = errors.New("the run would stop before evaluating anything")

func planCommand() *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   PlanCommand,
		Short: "Print what a run would evaluate for the target, without running it.",
		Long: "Work out what a run would do for the configured target and print it: the " +
			"catalogs it would evaluate, and for each requirement whether its steps would run " +
			"or, if not, the result it would get and why (not applicable, no steps, or an " +
			"invalid catalog entry), plus the requested catalogs it would skip. It reads the " +
			"same config as a run, but runs no loader, no step and no change, and writes no " +
			"results or log file. Exits with an error when the run would stop before " +
			"evaluating anything, such as for an applicability no requirement uses.",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if ActiveEvaluationOrchestrator == nil {
				return fmt.Errorf("no active evaluation orchestrator")
			}
			// A plan writes nothing: without this, setting up the config
			// creates the target's log file in the write directory.
			viper.Set("write", false)
			plan, planErr := ActiveEvaluationOrchestrator.Plan()
			var err error
			if jsonOut {
				err = pluginkit.WritePlanJSON(cmd.OutOrStdout(), plan)
			} else {
				err = pluginkit.WritePlanText(cmd.OutOrStdout(), plan)
			}
			if err != nil {
				return fmt.Errorf("writing the plan: %w", err)
			}
			if planErr != nil {
				return errRunWouldStop
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "Print the plan as JSON")
	return cmd
}

func publishManifestCommand() *cobra.Command {
	var catalogsOnly bool
	cmd := &cobra.Command{
		Use:   pluginkit.PublishManifestCommand,
		Short: "Emit the grc.store publish manifest (coordinate + evaluated catalogs) as JSON.",
		Long: "Print the machine-readable manifest `pvtr publish` consumes: the plugin's " +
			"grc.store coordinate and the control catalogs it evaluates. Fails if the plugin " +
			"author has not set orchestrator.Publisher. With --" + pluginkit.CatalogsOnlyFlag +
			", print only the declared catalogs, which needs no Publisher or License.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if ActiveEvaluationOrchestrator == nil {
				return fmt.Errorf("no active evaluation orchestrator")
			}
			var m pluginkit.PublishManifest
			if catalogsOnly {
				m.Catalogs = ActiveEvaluationOrchestrator.DeclaredCatalogs()
			} else {
				var err error
				m, err = ActiveEvaluationOrchestrator.PublishManifest()
				if err != nil {
					return err
				}
			}
			b, err := json.MarshalIndent(m, "", "  ")
			if err != nil {
				return fmt.Errorf("encoding publish manifest: %w", err)
			}
			_, err = cmd.OutOrStdout().Write(append(b, '\n'))
			return err
		},
	}
	cmd.Flags().BoolVar(&catalogsOnly, pluginkit.CatalogsOnlyFlag, false, "Print only the catalogs declared with AddCatalogs, without the publish checks")
	return cmd
}

func versionCommand(
	buildVersion, buildGitCommitHash, buildTime string) *cobra.Command {
	versionCmd := &cobra.Command{
		Use:          "version",
		Short:        "Display version details.",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			writer := tabwriter.NewWriter(cmd.OutOrStdout(), 1, 1, 1, ' ', 0)
			if viper.GetBool("verbose") {
				if _, err := fmt.Fprintf(writer, "Version:\t%s\nCommit:\t%s\nBuild Time:\t%s\n", buildVersion, buildGitCommitHash, buildTime); err != nil {
					return fmt.Errorf("writing version output: %w", err)
				}
				if err := writer.Flush(); err != nil {
					return fmt.Errorf("writing version output: %w", err)
				}
				return nil
			}
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), buildVersion); err != nil {
				return fmt.Errorf("writing version output: %w", err)
			}
			return nil
		},
	}
	versionCmd.Flags().BoolP("verbose", "v", false, "Display full version details including commit and build time")
	_ = viper.BindPFlag("verbose", versionCmd.Flags().Lookup("verbose"))
	return versionCmd
}
