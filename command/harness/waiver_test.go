package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/waiver"
)

type waiverBuffer struct{ bytes.Buffer }

func (*waiverBuffer) Flush() error { return nil }

// runWaiver runs `waiver <args>` as of 2026-12-15 and returns its output, exit
// code and error.
func runWaiver(t *testing.T, args ...string) (string, int, error) {
	t.Helper()
	previous := waiverNow
	waiverNow = func() time.Time { return time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { waiverNow = previous })

	out := &waiverBuffer{}
	cmd := GetWaiverCmd(func() Writer { return out })
	cmd.SetArgs(args)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	return out.String(), ExitCode(err), err
}

// waiverPath is a waiver file that does not exist yet.
func waiverPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), waiver.DefaultFile)
}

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

func TestWaiverList_EmptyAndExpired(t *testing.T) {
	path := waiverPath(t)
	out, code, _ := runWaiver(t, "list", "--file", path)
	if code != TestPass || !strings.Contains(out, "No waivers") {
		t.Errorf("list of nothing: %d %q", code, out)
	}
	if err := os.WriteFile(path, []byte("version: 1\nwaivers:\n  - {id: old, target: r, control: C1, reason: x, expires: 2026-01-01}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, _, _ = runWaiver(t, "list", "--file", path); !strings.Contains(out, "expired") {
		t.Errorf("an expired waiver is not marked:\n%s", out)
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
