package harness

import (
	"os"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

// seedWaivers writes a file with one live and one expired waiver.
func seedWaivers(t *testing.T) string {
	t.Helper()
	path := waiverPath(t)
	content := "version: 1\nwaivers:\n" +
		"  - {id: live, target: repo, control: C1, reason: x, expires: 2027-01-31}\n" +
		"  - {id: old, target: repo, control: C2, reason: x, expires: 2026-01-01}\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func waiverIDs(t *testing.T, path string) string {
	t.Helper()
	file, err := waiver.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	var out []string
	for _, w := range file.Waivers {
		out = append(out, w.ID)
	}
	return strings.Join(out, ",")
}

func TestWaiverRemove(t *testing.T) {
	path := seedWaivers(t)

	if _, code, _ := runWaiver(t, "remove", "live", "typo", "--file", path); code != BadUsage {
		t.Errorf("an unknown id: exit %d, want %d", code, BadUsage)
	}
	if got := waiverIDs(t, path); got != "live,old" {
		t.Fatalf("a refused removal changed the file: %s", got)
	}
	out, code, err := runWaiver(t, "remove", "live", "--file", path)
	if code != TestPass || !strings.Contains(out, "Removed live") {
		t.Fatalf("remove: %d %q %v", code, out, err)
	}
	if got := waiverIDs(t, path); got != "old" {
		t.Errorf("left %s", got)
	}
}

func TestWaiverPrune(t *testing.T) {
	path := seedWaivers(t)

	out, code, _ := runWaiver(t, "prune", "--file", path, "--dry-run")
	if code != TestPass || !strings.Contains(out, "Would remove old") || waiverIDs(t, path) != "live,old" {
		t.Fatalf("dry run: %d %q, left %s", code, out, waiverIDs(t, path))
	}
	out, code, _ = runWaiver(t, "prune", "--file", path)
	if code != TestPass || !strings.Contains(out, "Removed old") || waiverIDs(t, path) != "live" {
		t.Fatalf("prune: %d %q, left %s", code, out, waiverIDs(t, path))
	}
	if out, _, _ = runWaiver(t, "prune", "--file", path); !strings.Contains(out, "No expired waivers") {
		t.Errorf("a second prune printed %q", out)
	}
}

// Changing a file that is not there is a mistake, not an empty list.
func TestWaiverEdit_MissingFile(t *testing.T) {
	path := waiverPath(t)
	for _, args := range [][]string{{"remove", "live", "--file", path}, {"prune", "--file", path}} {
		if _, code, _ := runWaiver(t, args...); code != InternalError {
			t.Errorf("%s: exit %d, want %d", args[0], code, InternalError)
		}
	}
	if _, code, _ := runWaiver(t, "remove", "--file", path); code != BadUsage {
		t.Errorf("remove with no id: exit %d", code)
	}
}
