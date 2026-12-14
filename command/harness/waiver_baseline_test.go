package harness

import (
	"os"
	"strings"
	"testing"
)

func TestWaiverBaseline(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Failed", "C2": "Failed", "C3": "Passed"})
	path := waiverPath(t)
	args := []string{"baseline", dir, "--file", path, "--reason", "existing", "--days", "90"}

	out, code, err := runWaiver(t, append(args, "--dry-run")...)
	if code != TestPass || !strings.Contains(out, "Would add 2") {
		t.Fatalf("dry run: %d %v\n%s", code, err, out)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("a dry run wrote the file")
	}

	out, code, err = runWaiver(t, args...)
	if code != TestPass || !strings.Contains(out, "Added 2 to "+path+", expiring 2027-03-15") {
		t.Fatalf("baseline: %d %v\n%s", code, err, out)
	}
	if out, code, _ = runWaiver(t, "check", dir, "--file", path); code != TestPass {
		t.Errorf("check after a baseline: exit %d\n%s", code, out)
	}
	if out, _, _ = runWaiver(t, args...); !strings.Contains(out, "Nothing to add: 2 waived") {
		t.Errorf("a second baseline printed %q", out)
	}
}

func TestWaiverBaseline_Refusals(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Failed"})
	logOnly := t.TempDir()
	writeTargetFile(t, logOnly, "repo.log", []byte("started"))

	for name, tc := range map[string]struct {
		args []string
		code int
	}{
		"no reason":             {[]string{dir, "--days", "1"}, BadUsage},
		"no end":                {[]string{dir, "--reason", "r"}, BadUsage},
		"a bad level":           {[]string{dir, "--reason", "r", "--days", "1", "--fail-on", "x"}, BadUsage},
		"a run with no results": {[]string{logOnly, "--reason", "r", "--days", "1"}, InternalError},
	} {
		path := waiverPath(t)
		args := append([]string{"baseline", "--file", path}, tc.args...)
		if _, code, err := runWaiver(t, args...); code != tc.code {
			t.Errorf("%s: exit %d (%v), want %d", name, code, err, tc.code)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s: a refused baseline wrote the file", name)
		}
	}
}
