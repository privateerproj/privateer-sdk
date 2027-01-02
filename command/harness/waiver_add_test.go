package harness

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

func addArgs(path, control string, extra ...string) []string {
	return append([]string{"add", "--file", path, "--target", "repo", "--control", control, "--reason", "tracked"}, extra...)
}

func TestWaiverAddAndList(t *testing.T) {
	path := waiverPath(t)

	out, code, err := runWaiver(t, addArgs(path, "C1", "--days", "30")...)
	if code != TestPass {
		t.Fatalf("add: %v", err)
	}
	if !strings.Contains(out, "Added W-1") || !strings.Contains(out, "until 2027-01-14") {
		t.Errorf("add printed %q", out)
	}
	if _, code, err = runWaiver(t, addArgs(path, "C2", "--expires", "2027-03-01", "--requirement", "C2.1", "--catalog", "osps", "--owner", "@a", "--id", "mine")...); code != TestPass {
		t.Fatalf("second add: %v", err)
	}

	out, code, _ = runWaiver(t, "list", "--file", path)
	if code != TestPass {
		t.Fatalf("list exit %d", code)
	}
	for _, want := range []string{"W-1", "mine", "C2 (C2.1)", "2027-03-01", "active", "tracked"} {
		if !strings.Contains(out, want) {
			t.Errorf("list is missing %q:\n%s", want, out)
		}
	}

	out, _, _ = runWaiver(t, "list", "--file", path, "--json")
	var listed []waiver.Waiver
	if err := json.Unmarshal([]byte(out), &listed); err != nil || len(listed) != 2 || listed[1].Catalog != "osps" {
		t.Errorf("list --json = %s (%v)", out, err)
	}
}

func TestWaiverAdd_UsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"no end":           {},
		"both ends":        {"--days", "3", "--expires", "2027-01-01"},
		"zero days":        {"--days", "0"},
		"a past date":      {"--expires", "2020-01-01"},
		"not a date":       {"--expires", "soon"},
		"an unknown flag":  {"--until", "2027-01-01"},
		"a stray argument": {"extra", "--days", "3"},
	} {
		path := waiverPath(t)
		if _, code, err := runWaiver(t, addArgs(path, "C1", args...)...); code != BadUsage {
			t.Errorf("%s: exit %d (%v), want %d", name, code, err, BadUsage)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s: a refused add wrote the file", name)
		}
	}
}

func TestWaiverAdd_BadFile(t *testing.T) {
	path := waiverPath(t)
	if err := os.WriteFile(path, []byte("version: 7\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{addArgs(path, "C1", "--days", "3"), {"list", "--file", path}} {
		if _, code, _ := runWaiver(t, args...); code != InternalError {
			t.Errorf("%s: exit %d, want %d", args[0], code, InternalError)
		}
	}
}
