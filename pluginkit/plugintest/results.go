package plugintest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// UpdateEnv is the environment variable that makes Golden write its file
// instead of comparing against it: PLUGINTEST_UPDATE=1 go test ./...
const UpdateEnv = "PLUGINTEST_UPDATE"

// Results is what one RunSuite call evaluated.
type Results struct {
	catalogID string
	suite     *pluginkit.EvaluationSuite
}

// Result returns the result for the whole catalog, as pvtr run reports it.
func (r *Results) Result() gemara.Result {
	return r.suite.Result
}

// Requirement returns the assessment of the requirement id. It fails the
// test when the run has no such requirement.
func (r *Results) Requirement(t testing.TB, id string) *gemara.AssessmentLog {
	t.Helper()
	for _, log := range r.logs() {
		if log.Requirement.EntryId == id {
			return log
		}
	}
	t.Fatalf("plugintest: requirement %q is not in the results for %q; it has %v", id, r.catalogID, r.requirementIDs())
	return nil
}

// Expect checks that the requirement id has the result want and a message
// that contains msgContains. An empty msgContains matches any message.
func (r *Results) Expect(t testing.TB, id string, want gemara.Result, msgContains string) {
	t.Helper()
	got := r.Requirement(t, id)
	if got.Result != want {
		t.Errorf("plugintest: %s: result %v, want %v (message %q)", id, got.Result, want, got.Message)
	}
	if !strings.Contains(got.Message, msgContains) {
		t.Errorf("plugintest: %s: message %q does not contain %q", id, got.Message, msgContains)
	}
}

// Golden compares the results with the file at path. The file has one line
// per requirement, "<id>\t<result>\t<message>", sorted, so it holds no
// timestamps and stays the same from run to run. With PLUGINTEST_UPDATE set,
// Golden writes the file instead.
func (r *Results) Golden(t testing.TB, path string) {
	t.Helper()
	got := r.summary()
	if os.Getenv(UpdateEnv) != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("plugintest: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("plugintest: %v", err)
		}
		t.Logf("plugintest: wrote %s", path)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("plugintest: %v; run with %s=1 to create it", err, UpdateEnv)
	}
	if string(want) != got {
		t.Errorf("plugintest: results differ from %s (run with %s=1 to update it):\n%s",
			path, UpdateEnv, lineDiff(string(want), got))
	}
}

// logs returns every assessment in the run, in catalog order.
func (r *Results) logs() []*gemara.AssessmentLog {
	var logs []*gemara.AssessmentLog
	for _, evaluation := range r.suite.EvaluationLog.Evaluations {
		if evaluation == nil {
			continue
		}
		for _, log := range evaluation.AssessmentLogs {
			if log != nil {
				logs = append(logs, log)
			}
		}
	}
	return logs
}

func (r *Results) requirementIDs() []string {
	var ids []string
	for _, log := range r.logs() {
		ids = append(ids, log.Requirement.EntryId)
	}
	return ids
}

// checkStepIDs reports every key in steps that names no requirement in the
// run. The SDK skips such a key, and the requirement it was meant for then
// runs with no step.
func (r *Results) checkStepIDs(t testing.TB, ids []string) {
	t.Helper()
	known := r.requirementIDs()
	for _, id := range ids {
		if !slices.Contains(known, id) {
			t.Errorf("plugintest: steps has %q, which is not a requirement in %q; check it for a typo", id, r.catalogID)
		}
	}
}

// summary renders the results as Golden compares them.
func (r *Results) summary() string {
	var lines []string
	for _, log := range r.logs() {
		message := strings.Join(strings.Fields(log.Message), " ")
		lines = append(lines, fmt.Sprintf("%s\t%v\t%s", log.Requirement.EntryId, log.Result, message))
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n") + "\n"
}

// lineDiff lists the lines only in want with "-" and the lines only in got
// with "+".
func lineDiff(want, got string) string {
	wantLines := strings.Split(strings.TrimSuffix(want, "\n"), "\n")
	gotLines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	var b strings.Builder
	for _, line := range wantLines {
		if !slices.Contains(gotLines, line) {
			b.WriteString("- " + line + "\n")
		}
	}
	for _, line := range gotLines {
		if !slices.Contains(wantLines, line) {
			b.WriteString("+ " + line + "\n")
		}
	}
	return b.String()
}
