package harness

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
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

// writeWaivers writes a waiver file holding the given waivers, each a YAML flow
// mapping such as "{id: W-1, target: repo, control: C1, reason: x, expires: 2027-01-14}".
func writeWaivers(t *testing.T, path string, waivers ...string) {
	t.Helper()
	content := "version: 1\nwaivers:\n"
	for _, w := range waivers {
		content += "  - " + w + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const (
	waiverC1 = "{id: W-1, target: repo, control: C1, reason: tracked, expires: 2027-01-14}"
	waiverC2 = "{id: mine, target: repo, catalog: osps, control: C2, requirement: C2.1, reason: tracked, owner: '@a', expires: 2027-03-01}"
)

// A waiver on its last day is still active and the day after it is expired.
// A waiver applies through its last day and expires the day after.
func TestWaiverCheck_LastDay(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Failed", "C2": "Failed"})
	path := waiverPath(t)
	writeWaivers(t, path,
		"{id: today, target: repo, control: C1, reason: x, expires: 2026-12-15}",
		"{id: yesterday, target: repo, control: C2, reason: x, expires: 2026-12-14}")
	out, code, _ := runWaiver(t, "check", dir, "--file", path)
	if code != TestFail || !strings.Contains(out, "WAIVED    repo  C1") || !strings.Contains(out, "EXPIRED   repo  C2") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// What cannot be read is not a finding: it exits 3, not 1.
func TestWaiverCheck_BadFile(t *testing.T) {
	dir := resultsWith(t, map[string]string{"C1": "Failed"})
	for name, content := range map[string]string{
		"an unknown version": "version: 7\n",
		"an unknown key":     "version: 1\nwaivers:\n  - {id: a, target: r, control: C1, reason: x, expires: 2027-01-01, until: 2027-01-01}\n",
		"a missing reason":   "version: 1\nwaivers:\n  - {id: a, target: r, control: C1, expires: 2027-01-01}\n",
		"a repeated id":      "version: 1\nwaivers:\n  - {id: a, target: r, control: C1, reason: x, expires: 2027-01-01}\n  - {id: a, target: r, control: C2, reason: x, expires: 2027-01-01}\n",
	} {
		path := waiverPath(t)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, code, _ := runWaiver(t, "check", dir, "--file", path); code != InternalError {
			t.Errorf("%s: exit %d, want %d", name, code, InternalError)
		}
	}
}

func TestWaiverCheck_UsageErrors(t *testing.T) {
	path := waiverPath(t)
	for name, args := range map[string][]string{
		"an unknown flag":   {"check", "--file", path, "--until"},
		"a stray argument":  {"check", "a", "b"},
		"a subcommand typo": {"chek"},
	} {
		if _, code, err := runWaiver(t, args...); code != BadUsage {
			t.Errorf("%s: exit %d (%v), want %d", name, code, err, BadUsage)
		}
	}
}
