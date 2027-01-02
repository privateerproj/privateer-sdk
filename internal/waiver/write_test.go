package waiver

import (
	"errors"
	"strings"
	"testing"
)

func TestWriteText(t *testing.T) {
	outcome := Outcome{
		Blockers: []Blocker{
			{Kind: Corrupted, Target: "a", Catalog: "osps"},
			{Kind: SuiteFailed, Target: "b", Detail: "Unknown"},
			{Kind: Unreadable, Target: "c", Detail: "no results"},
		},
		Findings: []Finding{
			{Target: "repo", Control: "C3", Result: "Failed", State: Waived, Waivers: []string{"W-3"}, Message: "quiet"},
			{Target: "repo", Control: "C2", Result: "Failed", State: Expired, Waivers: []string{"W-2"}, Uncovered: []string{"C2.1"}},
			{Target: "repo", Control: "C1", Result: "Failed", State: Unwaived, Message: "broken", Uncovered: []string{"C1.1"}},
		},
		Expiring: []Waiver{{ID: "W-3", Expires: "2026-12-20"}},
		Unused:   []Waiver{{ID: "W-9"}},
		Unwaived: 1, Waived: 1, Expired: 1,
	}
	var out strings.Builder

	if err := outcome.WriteText(&out); err != nil {
		t.Fatalf("WriteText: %v", err)
	}

	want := `BLOCKED   a  a change could not be undone in osps
BLOCKED   b  the suite failed: Unknown
BLOCKED   c  results not known: no results
UNWAIVED  repo  C1  Failed
          broken
EXPIRED   repo  C2  Failed  [W-2]
          not covered: C2.1
WAIVED    repo  C3  Failed  [W-3]
Warning: waiver W-3 expires on 2026-12-20
Note: waiver W-9 matched nothing; consider removing it
1 unwaived, 1 expired, 1 waived, 3 blocked
`
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestWriteText_Empty(t *testing.T) {
	var out strings.Builder
	if err := (Outcome{}).WriteText(&out); err != nil || out.String() != "0 unwaived, 0 expired, 0 waived\n" {
		t.Errorf("got %q, %v", out.String(), err)
	}
}

// Text from a target must not be able to drive the terminal.
func TestWriteText_EscapesControlCharacters(t *testing.T) {
	outcome := Outcome{Findings: []Finding{{
		Target: "repo\x1b[2J", Control: "C1\n", Result: "Failed", State: Unwaived, Message: "a\rWAIVED",
	}}, Unwaived: 1}
	var out strings.Builder
	if err := outcome.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"\x1b", "\r", "C1\n\n"} {
		if strings.Contains(out.String(), raw) {
			t.Errorf("%q reached the output: %q", raw, out.String())
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestWriteText_ReportsAWriteFailure(t *testing.T) {
	if err := (Outcome{}).WriteText(failingWriter{}); err == nil {
		t.Error("expected the write error")
	}
}
