package results_test

import (
	"embed"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/results"
)

//go:embed testdata/roundtrip/*.yaml
var roundTripCatalogs embed.FS

var errRoundTripLoader = errors.New("fixture payload unavailable")

type roundTripRun struct {
	name, format string
	catalogs     []string
	failLoader   bool
}

// Write results with the same orchestrator and serializers that plugins use.
// Each call creates a fresh config, as a separate plugin process would.
func (run roundTripRun) write(t *testing.T, dir string) {
	t.Helper()
	err := run.evaluate(t, dir, nil)
	if run.failLoader {
		if err == nil || !strings.Contains(err.Error(), errRoundTripLoader.Error()) {
			t.Fatalf("%s: wanted a loader error, got %v", run.name, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("%s: mobilize: %v", run.name, err)
	}
}

func (run roundTripRun) evaluate(t *testing.T, dir string, setup func(*pluginkit.EvaluationOrchestrator, map[string][]gemara.AssessmentStep)) error {
	t.Helper()
	viper.Reset()
	defer viper.Reset()
	viper.Set("service", run.name)
	viper.Set("write", true)
	viper.Set("output", run.format)
	viper.Set("write-directory", dir)
	viper.Set("loglevel", "off")
	viper.Set("targets."+run.name+".policy.catalogs", run.catalogs)
	viper.Set("targets."+run.name+".policy.applicability", []string{"baseline"})

	o := &pluginkit.EvaluationOrchestrator{PluginName: "roundtrip-scanner", PluginVersion: "2.3.4"}
	o.AddLoader(func(*config.Config) (any, error) {
		if run.failLoader {
			return nil, errRoundTripLoader
		}
		return nil, nil
	})
	if err := o.AddReferenceCatalogs("testdata/roundtrip", roundTripCatalogs); err != nil {
		t.Fatal(err)
	}
	application := map[string][]gemara.AssessmentStep{
		"APP-A.1": {step(gemara.Passed, "default policy found")},
		"APP-A.2": {step(gemara.Failed, "service policy missing")},
		"APP-B.1": {step(gemara.Passed, "build reproduced")},
		"APP-C.1": {step(gemara.Unknown, "inventory unavailable")},
	}
	if setup != nil {
		setup(o, application)
	}
	if err := o.AddEvaluationSuite("application", nil, application); err != nil {
		t.Fatal(err)
	}
	if err := o.AddEvaluationSuite("operations", nil, map[string][]gemara.AssessmentStep{
		"OPS-A.1": {step(gemara.Passed, "playbook found")},
		"OPS-B.1": {step(gemara.NeedsReview, "drill record needs review")},
	}); err != nil {
		t.Fatal(err)
	}
	return o.Mobilize()
}

var wantApplicationControls = map[string]results.Control{
	"APP-A": {
		Result: "Failed",
		Assessments: []results.Assessment{{
			Requirement: "APP-A.2", Result: "Failed", Message: "service policy missing",
			Recommendation: "Require a reviewed access policy.",
		}},
	},
	"APP-B": {Result: "Passed"},
	"APP-C": {
		Result: "Unknown",
		Assessments: []results.Assessment{{
			Requirement: "APP-C.1", Result: "Unknown", Message: "inventory unavailable",
		}},
	},
}

var wantOperationsControls = map[string]results.Control{
	"OPS-A": {Result: "Passed"},
	"OPS-B": {
		Result: "Needs Review",
		Assessments: []results.Assessment{{
			Requirement: "OPS-B.1", Result: "Needs Review", Message: "drill record needs review",
			Recommendation: "Record a recovery drill.",
		}},
	},
}

func requireRoundTripSuite(t *testing.T, got results.Suite, catalogID, verdict string, counts map[string]int, wantControls map[string]results.Control) {
	t.Helper()
	if got.Catalog != catalogID || got.Result != verdict || got.Corrupted || !maps.Equal(got.Counts, counts) {
		t.Errorf("suite = %+v, want catalog %q with result %q and counts %v", got, catalogID, verdict, counts)
	}
	if len(got.Controls) != len(wantControls) {
		t.Fatalf("catalog %s controls = %+v, want %d", catalogID, got.Controls, len(wantControls))
	}
	seen := make(map[string]bool, len(got.Controls))
	for _, control := range got.Controls {
		want, ok := wantControls[control.ID]
		if !ok || seen[control.ID] || control.Result != want.Result || !reflect.DeepEqual(control.Assessments, want.Assessments) {
			t.Errorf("catalog %s control = %+v, want %+v exactly once", catalogID, control, want)
		}
		seen[control.ID] = true
	}
}

func TestSummarize_MultipleCatalogsRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		format, ext     string
		plugin, version string
	}{
		{format: "json", ext: ".json", plugin: "roundtrip-scanner", version: "2.3.4"},
		{format: "yaml", ext: ".yaml", plugin: "roundtrip-scanner", version: "2.3.4"},
		{format: "gemara", ext: ".yaml"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			dir := t.TempDir()
			run := roundTripRun{name: "workspace", format: tc.format, catalogs: []string{"operations", "application"}}
			run.write(t, dir)

			report, err := results.Summarize(dir, "WORKSPACE")
			if err != nil {
				t.Fatal(err)
			}
			wantCounts := map[string]int{"Passed": 2, "Needs Review": 1, "Unknown": 1, "Failed": 1}
			if report.Directory != dir || !maps.Equal(report.Counts, wantCounts) || report.Count("Failed", "Unknown", "Needs Review") != 3 {
				t.Errorf("report directory = %s, counts = %v, want %s with %v", report.Directory, report.Counts, dir, wantCounts)
			}
			if len(report.Targets) != 1 {
				t.Fatalf("target filter returned %+v", report.Targets)
			}
			target := report.Targets[0]
			wantPath := filepath.Join(dir, run.name, run.name+tc.ext)
			if target.Target != run.name || target.File != wantPath || target.Note != "" || target.Result != "Failed" ||
				target.Plugin != tc.plugin || target.PluginVersion != tc.version || !maps.Equal(target.Counts, wantCounts) {
				t.Errorf("target = %+v, want %s (%s %s) with Failed and counts %v", target, wantPath, tc.plugin, tc.version, wantCounts)
			}
			if len(target.Suites) != 2 {
				t.Fatalf("suites = %+v, want two catalog evaluations", target.Suites)
			}
			requireRoundTripSuite(t, target.Suites[0], "operations", "Needs Review",
				map[string]int{"Passed": 1, "Needs Review": 1}, wantOperationsControls)
			requireRoundTripSuite(t, target.Suites[1], "application", "Failed",
				map[string]int{"Failed": 1, "Passed": 1, "Unknown": 1}, wantApplicationControls)
		})
	}
}

func TestSummarize_MixedTargetsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	for _, run := range []roundTripRun{
		{name: "app", format: "json", catalogs: []string{"application"}},
		{name: "broken-payload", format: "yaml", catalogs: []string{"application"}, failLoader: true},
		{name: "ops", format: "gemara", catalogs: []string{"operations"}},
		{name: "upload", format: "sarif", catalogs: []string{"application"}},
		{name: "unreadable", format: "json", catalogs: []string{"operations"}},
	} {
		run.write(t, dir)
	}
	badFile := filepath.Join(dir, "unreadable", "unreadable.json")
	if err := os.WriteFile(badFile, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "unrelated"), 0o755); err != nil {
		t.Fatal(err)
	}

	report, err := results.Summarize(dir, "")
	if err == nil || !strings.Contains(err.Error(), badFile) {
		t.Errorf("expected a parse error naming %s, got %v", badFile, err)
	}
	wantCounts := map[string]int{"Passed": 2, "Failed": 1, "Needs Review": 1, "Unknown": 4}
	if !maps.Equal(report.Counts, wantCounts) {
		t.Errorf("report counts = %v, want %v", report.Counts, wantCounts)
	}
	wantNames := []string{"app", "broken-payload", "ops", "unreadable", "upload"}
	var gotNames []string
	for _, target := range report.Targets {
		gotNames = append(gotNames, target.Target)
	}
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("targets = %v, want %v", gotNames, wantNames)
	}
	app, ops := report.Targets[0], report.Targets[2]
	for _, tc := range []struct {
		target   results.Target
		ext      string
		suiteID  string
		result   string
		counts   map[string]int
		controls map[string]results.Control
	}{
		{app, ".json", "application", "Failed", map[string]int{"Failed": 1, "Passed": 1, "Unknown": 1}, wantApplicationControls},
		{ops, ".yaml", "operations", "Needs Review", map[string]int{"Needs Review": 1, "Passed": 1}, wantOperationsControls},
	} {
		if tc.target.Note != "" || tc.target.Result != tc.result || !maps.Equal(tc.target.Counts, tc.counts) ||
			tc.target.File != filepath.Join(dir, tc.target.Target, tc.target.Target+tc.ext) {
			t.Errorf("unexpected target: %+v", tc.target)
		}
		if len(tc.target.Suites) != 1 {
			t.Fatalf("target %s suites = %+v, want one", tc.target.Target, tc.target.Suites)
		}
		requireRoundTripSuite(t, tc.target.Suites[0], tc.suiteID, tc.result, tc.counts, tc.controls)
	}
	for _, tc := range []struct {
		target     results.Target
		file, note string
	}{
		{report.Targets[1], "", "wrote no results"},
		{report.Targets[3], badFile, "parsing"},
		{report.Targets[4], filepath.Join(dir, "upload", "upload.sarif"), "SARIF results are not summarized"},
	} {
		if tc.target.File != tc.file || !strings.Contains(tc.target.Note, tc.note) || tc.target.Result != "Unknown" ||
			len(tc.target.Suites) != 0 || !maps.Equal(tc.target.Counts, map[string]int{"Unknown": 1}) {
			t.Errorf("unavailable result = %+v, want file %q and note containing %q", tc.target, tc.file, tc.note)
		}
	}
	onlyOps, err := results.Summarize(dir, "OPS")
	if err != nil || len(onlyOps.Targets) != 1 || !reflect.DeepEqual(onlyOps.Targets[0], ops) || !maps.Equal(onlyOps.Counts, ops.Counts) {
		t.Errorf("filtered operations report = %+v (%v), want only %+v", onlyOps, err, ops)
	}
}

func TestSummarize_FormatSwitchRoundTrip(t *testing.T) {
	dir := t.TempDir()
	const name = "upgrade"
	jsonRun := roundTripRun{name: name, format: "json", catalogs: []string{"application"}}
	gemaraRun := roundTripRun{name: name, format: "gemara", catalogs: []string{"operations"}}
	jsonRun.write(t, dir)
	gemaraRun.write(t, dir)
	jsonFile := filepath.Join(dir, name, name+".json")
	gemaraFile := filepath.Join(dir, name, name+".yaml")
	older := time.Unix(1_700_000_000, 0)
	newer := older.Add(time.Hour)

	for _, tc := range []struct {
		latest, previous, catalog, verdict string
		counts                             map[string]int
	}{
		{gemaraFile, jsonFile, "operations", "Needs Review", map[string]int{"Passed": 1, "Needs Review": 1}},
		{jsonFile, gemaraFile, "application", "Failed", map[string]int{"Passed": 1, "Unknown": 1, "Failed": 1}},
	} {
		t.Run(filepath.Ext(tc.latest), func(t *testing.T) {
			if err := os.Chtimes(tc.previous, older, older); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(tc.latest, newer, newer); err != nil {
				t.Fatal(err)
			}
			report, err := results.Summarize(dir, "")
			if err != nil || len(report.Targets) != 1 || len(report.Targets[0].Suites) != 1 {
				t.Fatalf("summary = %+v (%v), want one target and suite", report, err)
			}
			got := report.Targets[0]
			if got.File != tc.latest || got.Result != tc.verdict || got.Suites[0].Catalog != tc.catalog ||
				!maps.Equal(got.Counts, tc.counts) || !maps.Equal(report.Counts, tc.counts) {
				t.Errorf("selected target = %+v, report counts = %v, want %s with catalog %s and counts %v",
					got, report.Counts, tc.latest, tc.catalog, tc.counts)
			}
		})
	}
}

func TestSummarize_CorruptionStopsLaterCatalogsRoundTrip(t *testing.T) {
	for _, format := range []string{"json", "yaml", "gemara"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			run := roundTripRun{name: "interrupted", format: format, catalogs: []string{"application", "operations"}}
			var applied, reverted bool
			err := run.evaluate(t, dir, func(o *pluginkit.EvaluationOrchestrator, steps map[string][]gemara.AssessmentStep) {
				viper.Set("invasive", true)
				change := pluginkit.Change{TargetName: run.name, Description: "fixture change"}
				change.AddFunctions(func(any) (any, error) {
					applied = true
					return nil, nil
				}, func(any) error {
					reverted = true
					return errors.New("fixture revert failed")
				})
				changes := &pluginkit.ChangeManager{}
				changes.AddChange("fixture", change)
				o.AddChangeManager(changes)
				steps["APP-A.1"] = []gemara.AssessmentStep{func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
					changes.Apply("fixture", run.name, nil)
					return gemara.Passed, "change applied", gemara.High
				}}
				steps["APP-A.2"] = []gemara.AssessmentStep{step(gemara.Passed, "service policy found")}
				steps["APP-C.1"] = []gemara.AssessmentStep{step(gemara.Passed, "inventory found")}
			})
			if err == nil || !applied || !reverted {
				t.Fatalf("expected a failed revert from the writer, got %v (applied=%t, reverted=%t)", err, applied, reverted)
			}
			report, err := results.Summarize(dir, "")
			if err != nil || len(report.Targets) != 1 || len(report.Targets[0].Suites) != 1 {
				t.Fatalf("summary = %+v (%v), want the target with exactly one evaluated catalog", report, err)
			}
			target := report.Targets[0]
			suite := target.Suites[0]
			if target.Result != "Failed" || suite.Catalog != "application" || !suite.Corrupted || suite.Result != "Failed" {
				t.Errorf("target = %+v, want Failed because its first catalog could not revert a change", target)
			}
			want := map[string]int{"Passed": 3, "Failed": 1}
			if len(suite.Controls) != 3 || !maps.Equal(suite.Counts, want) || !maps.Equal(target.Counts, want) || !maps.Equal(report.Counts, want) {
				t.Errorf("suite = %+v, target counts = %v, report counts = %v, want three passing controls and one suite failure",
					suite, target.Counts, report.Counts)
			}
		})
	}
}
