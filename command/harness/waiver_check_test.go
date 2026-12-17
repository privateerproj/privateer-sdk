package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"

	"github.com/privateerproj/privateer-sdk/waiver"
)

// resultsWith writes the results of one target whose controls have these
// results, by control ID, and returns the directory.
func resultsWith(t *testing.T, controls map[string]string) string {
	t.Helper()
	var evaluations []map[string]any
	for id, result := range controls {
		evaluations = append(evaluations, map[string]any{
			"name": id, "result": result, "control": map[string]string{"entry-id": id},
		})
	}
	data, err := json.Marshal(map[string]any{"evaluation-suites": []map[string]any{{
		"catalog-id": "osps", "result": "Passed",
		"control-evaluations": map[string]any{"evaluations": evaluations},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTargetFile(t, dir, "repo.json", data)
	return dir
}

func writeTargetFile(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	target := filepath.Join(dir, "repo")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, name), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWaiverCheck(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Failed", "C2": "Passed", "C3": "Needs Review"})
	path := waiverPath(t)

	out, code, _ := runWaiver(t, "check", dir, "--file", waiverPath(t))
	if code != InternalError {
		t.Errorf("a missing --file: exit %d, want %d (%s)", code, InternalError, out)
	}
	if _, code, err := runWaiver(t, addArgs(path, "C1", "--days", "30")...); code != TestPass {
		t.Fatal(err)
	}

	out, code, err := runWaiver(t, "check", dir, "--file", path)
	if code != TestPass || !strings.Contains(out, "WAIVED    repo  C1") {
		t.Errorf("all waived: exit %d (%v)\n%s", code, err, out)
	}
	out, code, _ = runWaiver(t, "check", dir, "--file", path, "--fail-on", "needs-review")
	if code != TestFail || !strings.Contains(out, "UNWAIVED  repo  C3") {
		t.Errorf("needs review: exit %d\n%s", code, out)
	}
	_, code, err = runWaiver(t, "check", dir, "--file", path, "--max-days", "7")
	if code != TestFail || !strings.Contains(err.Error(), "W-1") {
		t.Errorf("too long: exit %d (%v)", code, err)
	}

	out, _, _ = runWaiver(t, "check", dir, "--file", path, "--json")
	var outcome waiver.Outcome
	if err := json.Unmarshal([]byte(out), &outcome); err != nil || outcome.Waived != 1 {
		t.Errorf("--json = %s (%v)", out, err)
	}
}

// With no waiver file at the default name, every finding is unwaived.
func TestWaiverCheck_NoWaiverFile(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Failed"})
	t.Chdir(t.TempDir())
	out, code, _ := runWaiver(t, "check", dir)
	if code != TestFail || !strings.Contains(out, "1 unwaived") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

func TestWaiverCheck_ResultsDirectory(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Passed"})
	viper.Set("write-directory", dir)
	t.Cleanup(viper.Reset)
	if out, code, err := runWaiver(t, "check"); code != TestPass {
		t.Errorf("write-directory: exit %d (%v)\n%s", code, err, out)
	}
}

// Results that cannot be read must never pass.
func TestWaiverCheck_Unreadable(t *testing.T) {
	broken := t.TempDir()
	writeTargetFile(t, broken, "repo.json", []byte("{"))
	logOnly := t.TempDir()
	writeTargetFile(t, logOnly, "repo.log", []byte("started"))

	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no directory":             {[]string{filepath.Join(t.TempDir(), "none")}, InternalError},
		"an empty directory":       {[]string{t.TempDir()}, InternalError},
		"a broken file":            {[]string{broken}, InternalError},
		"a target that wrote none": {[]string{logOnly}, TestFail},
		"an unknown target":        {[]string{logOnly, "--target", "other"}, InternalError},
		"a bad level":              {[]string{logOnly, "--fail-on", "warning"}, BadUsage},
		"a negative limit":         {[]string{logOnly, "--max-days", "-1"}, BadUsage},
		"two directories":          {[]string{"a", "b"}, BadUsage},
	} {
		if _, code, err := runWaiver(t, append([]string{"check"}, tc.args...)...); code != tc.code {
			t.Errorf("%s: exit %d (%v), want %d", name, code, err, tc.code)
		}
	}
}
