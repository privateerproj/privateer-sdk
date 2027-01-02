package results_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gemaraproj/go-gemara"
	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/config"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/results"
)

const catalog = `metadata:
  id: test-catalog
  author: {id: test, name: test, type: Software}
title: Test
controls:
  - id: C1
    title: Passes
    objective: o
    assessment-requirements:
      - {id: C1.1, text: t, applicability: [all]}
  - id: C2
    title: Fails
    objective: o
    assessment-requirements:
      - {id: C2.1, text: t, applicability: [all], recommendation: fix it}
`

func step(result gemara.Result, message string) gemara.AssessmentStep {
	return func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
		return result, message, gemara.High
	}
}

// writeRun evaluates a small catalog and writes its results the way a plugin
// does, so these tests fail if the writer's format changes under the reader.
func writeRun(t *testing.T, dir, output string, options ...func(*pluginkit.EvaluationOrchestrator, map[string][]gemara.AssessmentStep)) {
	t.Helper()
	writeRunFor(t, dir, "repo", output, options...)
}

// writeRunFor is writeRun for a target with the given name.
func writeRunFor(t *testing.T, dir, service, output string, options ...func(*pluginkit.EvaluationOrchestrator, map[string][]gemara.AssessmentStep)) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)
	viper.Set("service", service)
	viper.Set("write", true)
	viper.Set("write-directory", dir)
	viper.Set("output", output)
	viper.Set("loglevel", "off")
	viper.Set("targets."+service+".policy.catalogs", []string{"test-catalog"})
	viper.Set("targets."+service+".policy.applicability", []string{"all"})

	orchestrator := &pluginkit.EvaluationOrchestrator{PluginName: "scanner", PluginVersion: "1.2.3"}
	orchestrator.AddLoader(func(*config.Config) (any, error) { return "payload", nil })
	if err := orchestrator.AddReferenceCatalogs("data", fstest.MapFS{"data/c.yaml": {Data: []byte(catalog)}}); err != nil {
		t.Fatalf("catalog: %v", err)
	}
	steps := map[string][]gemara.AssessmentStep{
		"C1.1": {step(gemara.Passed, "fine")},
		"C2.1": {step(gemara.Failed, "broken")},
	}
	if err := orchestrator.AddEvaluationSuite("test-catalog", nil, steps); err != nil {
		t.Fatalf("suite: %v", err)
	}
	for _, option := range options {
		option(orchestrator, steps)
	}
	// A failed revert is returned as an error, with the results still written.
	if err := orchestrator.Mobilize(); err != nil && len(options) == 0 {
		t.Fatalf("mobilize: %v", err)
	}
}

func TestSummarize_ReadsWhatPluginkitWrites(t *testing.T) {
	for _, output := range []string{"yaml", "json", "gemara"} {
		t.Run(output, func(t *testing.T) {
			dir := t.TempDir()
			writeRun(t, dir, output)

			report, err := results.Summarize(dir, "")
			if err != nil {
				t.Fatalf("Summarize: %v", err)
			}
			if len(report.Targets) != 1 || len(report.Targets[0].Suites) != 1 {
				t.Fatalf("report = %+v", report)
			}
			target := report.Targets[0]
			if target.Target != "repo" || target.Result != "Failed" {
				t.Errorf("target = %s, result = %s", target.Target, target.Result)
			}
			if report.Count("Passed") != 1 || report.Count("Failed") != 1 || report.Count("Passed", "Failed") != 2 {
				t.Errorf("counts = %v", report.Counts)
			}
			var failed results.Control
			for _, control := range target.Suites[0].Controls {
				if control.ID == "C2" {
					failed = control
				}
			}
			if len(failed.Assessments) != 1 || failed.Assessments[0].Requirement != "C2.1" ||
				failed.Assessments[0].Message != "broken" || failed.Assessments[0].Recommendation != "fix it" {
				t.Errorf("C2 = %+v", failed)
			}
			if got := target.Suites[0].Catalog; got != "test-catalog" {
				t.Errorf("catalog = %q", got)
			}
			// The bare gemara log carries no plugin identity.
			if output != "gemara" && (target.Plugin != "scanner" || target.PluginVersion != "1.2.3") {
				t.Errorf("plugin = %s %s", target.Plugin, target.PluginVersion)
			}
		})
	}
}

func write(t *testing.T, dir, target, name, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, target), 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, target, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A suite that fails before evaluating writes no controls, and the plugin still
// fails the run on it.
func TestSummarize_CrashedSuiteIsNotAPass(t *testing.T) {
	const empty = `metadata:
  id: empty-catalog
  author: {id: test, name: test, type: Software}
title: Empty
controls:
  - {id: C9, title: No requirements, objective: o}
`
	for _, output := range []string{"yaml", "json", "gemara"} {
		t.Run(output, func(t *testing.T) {
			dir := t.TempDir()
			writeRun(t, dir, output, func(o *pluginkit.EvaluationOrchestrator, steps map[string][]gemara.AssessmentStep) {
				steps["C2.1"] = []gemara.AssessmentStep{step(gemara.Passed, "fine")}
				viper.Set("targets.repo.policy.catalogs", []string{"test-catalog", "empty-catalog"})
				if err := o.AddReferenceCatalogs("data", fstest.MapFS{"data/e.yaml": {Data: []byte(empty)}}); err != nil {
					t.Fatalf("catalog: %v", err)
				}
				if err := o.AddEvaluationSuite("empty-catalog", nil, steps); err != nil {
					t.Fatalf("suite: %v", err)
				}
			})
			report, err := results.Summarize(dir, "")
			if err != nil {
				t.Fatal(err)
			}
			if got := report.Targets[0].Result; got != "Unknown" || report.Count("Unknown") != 1 || report.Count("Passed") != 2 {
				t.Errorf("result = %s, counts = %v", got, report.Counts)
			}
		})
	}
}

// The corrupted state is written by pluginkit, so a change to how it records it
// fails here.
func TestSummarize_FailedRevertIsNotAPass(t *testing.T) {
	for _, output := range []string{"yaml", "json", "gemara"} {
		t.Run(output, func(t *testing.T) {
			dir := t.TempDir()
			writeRun(t, dir, output, func(o *pluginkit.EvaluationOrchestrator, steps map[string][]gemara.AssessmentStep) {
				viper.Set("invasive", true)
				change := pluginkit.Change{TargetName: "bucket", Description: "make public"}
				change.AddFunctions(
					func(any) (any, error) { return nil, nil },
					func(any) error { return errors.New("cannot revert") },
				)
				changes := &pluginkit.ChangeManager{}
				changes.AddChange("publish", change)
				o.AddChangeManager(changes)
				steps["C1.1"] = []gemara.AssessmentStep{func(any) (gemara.Result, string, gemara.ConfidenceLevel) {
					changes.Apply("publish", "bucket", nil)
					return gemara.Passed, "fine", gemara.High
				}}
				steps["C2.1"] = []gemara.AssessmentStep{step(gemara.Passed, "fine")}
			})
			report, err := results.Summarize(dir, "")
			if err != nil {
				t.Fatal(err)
			}
			if target := report.Targets[0]; target.Result != "Failed" || !target.Suites[0].Corrupted {
				t.Errorf("a corrupted target must not pass: %+v", target)
			}
			// Both controls passed, so only the suite can fail a gate on counts.
			if report.Count("Failed") != 1 || report.Count("Passed") != 2 {
				t.Errorf("counts = %v", report.Counts)
			}
		})
	}
}

// Every other target is still reported when one cannot be.
func TestSummarize_UnreadTargetsAreCounted(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "good", "good.yaml", "evaluation-suites:\n- result: Passed\n  control-evaluations:\n    evaluations: [{name: C, result: Passed}]\n")
	write(t, dir, "crashed", "crashed.log", "loader failed")
	write(t, dir, "sarif", "sarif.sarif", "{}")
	write(t, dir, "junit", "junit.xml", "<testsuites></testsuites>")
	write(t, dir, "markdown", "markdown.md", "# Results for markdown\n")
	write(t, dir, "broken", "broken.json", "{")

	report, err := results.Summarize(dir, "")

	if err == nil || !strings.Contains(err.Error(), "broken.json") {
		t.Errorf("err = %v, want the broken file named", err)
	}
	got := map[string]string{}
	for _, target := range report.Targets {
		got[target.Target] = target.Result
		if target.Target != "good" && target.Note == "" {
			t.Errorf("%s has no note", target.Target)
		}
	}
	want := map[string]string{"good": "Passed", "crashed": "Unknown", "sarif": "Unknown", "junit": "Unknown", "markdown": "Unknown", "broken": "Unknown"}
	if !maps.Equal(got, want) || report.Count("Unknown") != 5 {
		t.Errorf("targets = %v, counts = %v", got, report.Counts)
	}
}

func TestSummarize_NotRunOverridesNothing(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "repo", "repo.yaml", "evaluation-suites:\n- result: Passed\n  control-evaluations:\n    evaluations: [{name: A, result: Passed}, {name: B, result: Not Run}]\n")
	report, err := results.Summarize(dir, "")
	if err != nil || report.Targets[0].Result != "Passed" {
		t.Errorf("result = %v %v", report.Targets, err)
	}
}

func TestSummarize_Corrupted(t *testing.T) {
	const control = "[{name: C, result: Passed, control: {entry-id: C}}]"
	for name, content := range map[string]string{
		"envelope field":  "evaluation-suites:\n- corrupted-state: true\n  control-evaluations:\n    evaluations: " + control + "\n",
		"bare log marker": "- metadata: {id: x, description: 'x; corrupted-state: true'}\n  evaluations: " + control + "\n",
	} {
		dir := t.TempDir()
		write(t, dir, "repo", "repo.yaml", content)
		report, err := results.Summarize(dir, "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if target := report.Targets[0]; target.Result != "Failed" || !target.Suites[0].Corrupted {
			t.Errorf("%s: a corrupted target must not pass: %+v", name, target)
		}
	}
}

func TestSummarize_UnknownResultIsNotAPass(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "repo", "repo.json", `{"evaluation-suites":[{"control-evaluations":{"evaluations":[{"name":"C","result":"Splendid"}]}}]}`)
	report, err := results.Summarize(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Targets[0]; got.Result != "Unknown" || got.Suites[0].Controls[0].ID != "C" {
		t.Errorf("target = %+v", got)
	}
}

func TestSummarize_DistinguishesEmptyRunsFromUnrecognizedFiles(t *testing.T) {
	for _, tc := range []struct {
		name, ext, content string
		valid              bool
	}{
		{name: "empty Gemara list", ext: "yaml", content: "[]\n", valid: true},
		{name: "empty YAML envelope", ext: "yaml", content: "evaluation-suites: []\n", valid: true},
		{name: "null suites in YAML envelope", ext: "yaml", content: "evaluation-suites: null\n", valid: true},
		{name: "empty JSON envelope", ext: "json", content: `{"evaluation-suites":[]}`, valid: true},
		{name: "null suites in JSON envelope", ext: "json", content: `{"evaluation-suites":null}`, valid: true},
		{name: "unrelated YAML mapping", ext: "yaml", content: "plugin-name: another-tool\n"},
		{name: "unrelated JSON object", ext: "json", content: `{"other-results":[]}`},
		{name: "null YAML document", ext: "yaml", content: "null\n"},
		{name: "null JSON document", ext: "json", content: "null"},
		{name: "empty YAML document", ext: "yaml", content: "# no document\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := write(t, dir, "repo", "repo."+tc.ext, tc.content)
			report, err := results.Summarize(dir, "")
			if len(report.Targets) != 1 {
				t.Fatalf("expected one target, got %+v", report)
			}
			target := report.Targets[0]
			if tc.valid {
				if err != nil || target.Result != "Not Run" || target.Note != "" || len(report.Counts) != 0 {
					t.Errorf("expected an empty run, got %+v (%v)", report, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), file) {
				t.Errorf("expected an error naming %s, got %v", file, err)
			}
			if target.Result != "Unknown" || target.Note == "" || report.Count("Unknown") != 1 {
				t.Errorf("expected one Unknown finding, got %+v", report)
			}
		})
	}
}

func TestSummarize_CorruptionMarkerMatchesWrittenStatus(t *testing.T) {
	const suffix = "; corrupted-state: true (an invasive change failed to revert and the target may be in a bad state)"
	for _, tc := range []struct {
		name, description string
		corrupted         bool
	}{
		{name: "generated marker", description: "Privateer evaluation of service 'repo' against control catalog 'policy'" + suffix, corrupted: true},
		{name: "short marker", description: "Evaluation of repo; corrupted-state: true", corrupted: true},
		{name: "quoted catalog name", description: "Privateer evaluation of service 'repo' against control catalog 'policy; corrupted-state: true'"},
		{name: "quoted service name", description: "Privateer evaluation of service 'repo; corrupted-state: true' against control catalog 'policy'"},
		{name: "embedded text", description: "The previous run reported corrupted-state: true but this run succeeded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "repo", "repo.yaml", "- metadata:\n    description: |\n      "+tc.description+"\n"+
				"  result: Passed\n  evaluations: [{name: C, result: Passed}]\n")
			report, err := results.Summarize(dir, "")
			if err != nil {
				t.Fatal(err)
			}
			target := report.Targets[0]
			suite := target.Suites[0]
			want := "Passed"
			wantFailed := 0
			if tc.corrupted {
				want = "Failed"
				wantFailed = 1
			}
			if suite.Corrupted != tc.corrupted || suite.Result != want || target.Result != want {
				t.Errorf("suite result = %s (corrupted=%t), target result = %s, want both %s", suite.Result, suite.Corrupted, target.Result, want)
			}
			if report.Count("Failed") != wantFailed || report.Count("Passed") != 1 {
				t.Errorf("unexpected finding counts: %v", report.Counts)
			}
		})
	}
}

func TestSummarize_NewestFileAndTargetFilter(t *testing.T) {
	dir := t.TempDir()
	stale := write(t, dir, "repo", "repo.json", "{")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(stale, past, past); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "repo", "repo.sarif", "{}")
	write(t, dir, "other", "other.yaml", "evaluation-suites: []\n")

	report, err := results.Summarize(dir, "REPO")
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Targets) != 1 || report.Targets[0].Note == "" || report.Targets[0].Result != "Unknown" {
		t.Errorf("targets = %+v", report.Targets)
	}
	report, err = results.Summarize(dir, "other")
	if err != nil || report.Targets[0].Result != "Not Run" {
		t.Errorf("empty run: %v %+v", err, report.Targets)
	}
}

// A format that is not summarized still counts as the newest file, so an older
// result in a reused write directory is not reported as the current one.
func TestSummarize_NewerUnreadFormatHidesStaleResult(t *testing.T) {
	for file, format := range map[string]string{"repo.sarif": "SARIF", "repo.xml": "JUnit", "repo.md": "Markdown"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			stale := write(t, dir, "repo", "repo.yaml", "evaluation-suites:\n- result: Passed\n  control-evaluations:\n    evaluations: [{name: C, result: Passed}]\n")
			past := time.Now().Add(-time.Hour)
			if err := os.Chtimes(stale, past, past); err != nil {
				t.Fatal(err)
			}
			newer := write(t, dir, "repo", file, "")

			report, err := results.Summarize(dir, "repo")
			if err != nil {
				t.Fatal(err)
			}
			got := report.Targets[0]
			if got.Result != "Unknown" || got.File != newer || !strings.Contains(got.Note, format+" results are not summarized") {
				t.Errorf("target = %+v, want Unknown from %s", got, newer)
			}
		})
	}
}

func TestSummarize_Errors(t *testing.T) {
	broken := t.TempDir()
	write(t, broken, "repo", "repo.json", "{")
	empty := t.TempDir()
	for name, tc := range map[string]struct{ dir, target, want string }{
		"no directory":   {dir: filepath.Join(empty, "none"), want: "no results directory"},
		"nothing in it":  {dir: empty, want: "no result files"},
		"unknown target": {dir: broken, target: "nope", want: `no results for target "nope"`},
		"broken file":    {dir: broken, want: "parsing"},
	} {
		_, err := results.Summarize(tc.dir, tc.target)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	// A caller can tell a missing directory apart to add its own advice.
	if _, err := results.Summarize(filepath.Join(empty, "none"), ""); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want fs.ErrNotExist", err)
	}
}

func TestOrderIsACopy(t *testing.T) {
	order := results.Order()
	order[0] = "changed"
	if results.Order()[0] != "Failed" {
		t.Error("Order must not expose the package's slice")
	}
}

// A target whose files cannot be accessed must not drop the ones after it. A
// link to itself fails to stat on every system that has links.
func TestSummarize_AccessErrorKeepsLaterTargets(t *testing.T) {
	for _, file := range []string{"a.yaml", "a.log"} {
		t.Run(file, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(dir, "a", file)
			if err := os.Symlink(link, link); err != nil {
				t.Skipf("cannot create a symlink here: %v", err)
			}
			write(t, dir, "b", "b.yaml", "evaluation-suites:\n- result: Passed\n  control-evaluations:\n    evaluations: [{name: C, result: Passed}]\n")

			report, err := results.Summarize(dir, "")

			if err == nil || !strings.Contains(err.Error(), file) {
				t.Errorf("err = %v, want %s named", err, file)
			}
			if len(report.Targets) != 2 || report.Targets[0].Result != "Unknown" || report.Targets[1].Result != "Passed" {
				t.Errorf("targets = %+v", report.Targets)
			}
		})
	}
}

// A target is named by the user, and "owner/repo" is a natural name for a
// GitHub one. Its results land in one directory, whose name Summarize accepts
// the target's own name for.
func TestSummarize_TargetNamedWithASeparator(t *testing.T) {
	for _, output := range []string{"yaml", "json"} {
		t.Run(output, func(t *testing.T) {
			dir := t.TempDir()
			writeRunFor(t, dir, "owner/repo", output)

			if _, err := os.Stat(filepath.Join(dir, "owner_repo", "owner_repo."+output)); err != nil {
				t.Fatalf("results are not in one directory named for the target: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "owner")); !os.IsNotExist(err) {
				t.Errorf("a directory named owner was created (stat error %v)", err)
			}

			for _, target := range []string{"", "owner/repo", "OWNER/REPO", "owner_repo"} {
				report, err := results.Summarize(dir, target)
				if err != nil {
					t.Fatalf("Summarize(%q): %v", target, err)
				}
				if len(report.Targets) != 1 || report.Targets[0].Target != "owner_repo" || report.Targets[0].Result != "Failed" {
					t.Errorf("Summarize(%q) = %+v, want the one target owner_repo, Failed", target, report.Targets)
				}
			}
			if _, err := results.Summarize(dir, "other/repo"); err == nil {
				t.Error("Summarize of a different target found results")
			}
		})
	}
}

// A name that leads out of the write directory must not write there.
func TestSummarize_TargetNamedWithDotDotStaysInTheWriteDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "write")
	writeRunFor(t, dir, "../escape", "yaml")

	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "write" {
		t.Fatalf("%s holds %v, want only the write directory", base, entries)
	}
	report, err := results.Summarize(dir, "../escape")
	if err != nil {
		t.Fatalf("Summarize: %v", err)
	}
	if len(report.Targets) != 1 || report.Targets[0].Target != ".._escape" {
		t.Errorf("targets = %+v, want one named .._escape", report.Targets)
	}
}

// A name that was already one path element keeps its directory.
func TestSummarize_OrdinaryTargetNamesAreUnchanged(t *testing.T) {
	dir := t.TempDir()
	writeRunFor(t, dir, "my service-1.2", "yaml")
	if _, err := os.Stat(filepath.Join(dir, "my service-1.2", "my service-1.2.yaml")); err != nil {
		t.Fatalf("results for an ordinary name moved: %v", err)
	}
}
