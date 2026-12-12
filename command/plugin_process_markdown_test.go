package command

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRun_PluginProcessMarkdown runs a real plugin process with output
// markdown, the way pvtr passes it, and reads the summary the plugin writes.
func TestRun_PluginProcessMarkdown(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome string
		code    int
		result  string
	}{
		{"passing step", "pass", TestPass, "Passed"},
		{"failing step", "fail", TestFail, "Failed"},
		{"step that needs review", "review", TestFail, "Needs Review"},
		{"step with an unknown result", "other", TestFail, "Unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newProcessRun(t, processTarget{name: "svc", mode: processPlugin, vars: outcome(tc.outcome)})
			// The last value of a repeated variable wins, so this overrides
			// the json output newProcessRun sets.
			r.setEnv("PVTR_OUTPUT=markdown")
			if code := r.run(); code != tc.code {
				t.Fatalf("exit = %d, want %d; log:\n%s", code, tc.code, r.log.String())
			}

			data, err := os.ReadFile(filepath.Join(r.results, "svc", "svc.md"))
			if err != nil {
				t.Fatalf("no Markdown summary: %v", err)
			}
			if _, err := os.Stat(filepath.Join(r.results, "svc", "svc.json")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a json report was written too: %v", err)
			}
			doc := string(data)
			for _, want := range []string{
				"# Results for svc\n",
				"- Plugin: process-plugin 1.0.0\n",
				"- Result: **" + tc.result + "**\n",
				"\n## " + processCatalog + ": " + tc.result + "\n",
				"| " + tc.result + " | PROC.C01 | PROC.C01.TR01",
			} {
				if !strings.Contains(doc, want) {
					t.Errorf("summary is missing %q:\n%s", want, doc)
				}
			}
			// A summary lists what needs attention exactly when the run
			// exits TestFail.
			if listed := strings.Contains(doc, "### Needs attention (1)"); listed != (tc.code == TestFail) {
				t.Errorf("needs attention listed = %v for exit %d:\n%s", listed, tc.code, doc)
			}
		})
	}
}
