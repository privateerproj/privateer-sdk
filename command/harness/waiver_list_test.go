package harness

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/waiver"
)

func TestWaiverList(t *testing.T) {
	path := waiverPath(t)
	writeWaivers(t, path, waiverC1, waiverC2)

	out, code, _ := runWaiver(t, "list", "--file", path)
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
	writeWaivers(t, path, "{id: old, target: r, control: C1, reason: x, expires: 2026-01-01}")
	if out, _, _ = runWaiver(t, "list", "--file", path); !strings.Contains(out, "expired") {
		t.Errorf("an expired waiver is not marked:\n%s", out)
	}
}

// A waiver on its last day is still active and the day after it is expired.
func TestWaiverList_LastDay(t *testing.T) {
	path := waiverPath(t)
	writeWaivers(t, path,
		"{id: today, target: r, control: C1, reason: x, expires: 2026-12-15}",
		"{id: yesterday, target: r, control: C2, reason: x, expires: 2026-12-14}")
	out, _, _ := runWaiver(t, "list", "--file", path)
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "today") && !strings.Contains(line, "active"):
			t.Errorf("a waiver on its last day is not active: %q", line)
		case strings.HasPrefix(line, "yesterday") && !strings.Contains(line, "expired"):
			t.Errorf("a waiver past its last day is not expired: %q", line)
		}
	}
}

// What cannot be read is not a finding: it exits 3, not 1.
func TestWaiverList_BadFile(t *testing.T) {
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
		if _, code, _ := runWaiver(t, "list", "--file", path); code != InternalError {
			t.Errorf("%s: exit %d, want %d", name, code, InternalError)
		}
	}
}

func TestWaiverList_UsageErrors(t *testing.T) {
	path := waiverPath(t)
	for name, args := range map[string][]string{
		"an unknown flag":  {"list", "--file", path, "--until"},
		"a stray argument": {"list", "--file", path, "extra"},
	} {
		if _, code, err := runWaiver(t, args...); code != BadUsage {
			t.Errorf("%s: exit %d (%v), want %d", name, code, err, BadUsage)
		}
	}
}
