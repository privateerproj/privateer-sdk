package shared

import (
	"errors"
	"testing"
)

func TestMergeExitCode(t *testing.T) {
	tests := []struct {
		name       string
		prev, next int
		want       int
	}{
		{"TestPass over TestPass keeps TestPass", TestPass, TestPass, TestPass},
		{"TestFail beats TestPass", TestPass, TestFail, TestFail},
		{"TestPass after TestFail keeps TestFail", TestFail, TestPass, TestFail},
		{"BadUsage beats TestFail", TestFail, BadUsage, BadUsage},
		{"TestFail does not downgrade BadUsage", BadUsage, TestFail, BadUsage},
		{"InternalError beats BadUsage", BadUsage, InternalError, InternalError},
		{"BadUsage does not downgrade InternalError", InternalError, BadUsage, InternalError},
		{"InternalError beats TestFail", TestFail, InternalError, InternalError},
		{"InternalError beats TestPass", TestPass, InternalError, InternalError},
		{"Aborted beats TestPass", TestPass, Aborted, Aborted},
		{"Aborted beats TestFail", TestFail, Aborted, Aborted},
		{"BadUsage beats Aborted", Aborted, BadUsage, BadUsage},
		{"NoTests beats TestPass", TestPass, NoTests, NoTests},
		{"TestFail beats NoTests", NoTests, TestFail, TestFail},
		{"unknown code after TestPass merges as InternalError", TestPass, 7, InternalError},
		{"code past the canonical set merges as InternalError", TestPass, exitCodeCount, InternalError},
		{"large unknown code merges as InternalError", TestPass, 42, InternalError},
		{"negative code merges as InternalError", TestPass, -1, InternalError},
		{"unknown code beats TestFail", TestFail, 42, InternalError},
		{"TestPass after unknown code keeps InternalError", 42, TestPass, InternalError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MergeExitCode(tt.prev, tt.next); got != tt.want {
				t.Errorf("MergeExitCode(%d, %d) = %d, want %d", tt.prev, tt.next, got, tt.want)
			}
		})
	}
}

// TestExitSeverityCoversEveryExitCode fails when a code is added without its
// own exitSeverity entry, which would otherwise merge as TestPass. Severities
// must also be unique, since MergeExitCode keeps the earlier code on a tie.
func TestExitSeverityCoversEveryExitCode(t *testing.T) {
	if len(exitSeverity) != exitCodeCount {
		t.Errorf("exitSeverity has %d entries for %d exit codes", len(exitSeverity), exitCodeCount)
	}
	codeBySeverity := map[int]int{}
	for code := range exitCodeCount {
		severity, ok := exitSeverity[code]
		if !ok {
			t.Errorf("exit code %d has no exitSeverity entry", code)
			continue
		}
		if otherCode, taken := codeBySeverity[severity]; taken {
			t.Errorf("exit codes %d and %d share severity %d", otherCode, code, severity)
		}
		codeBySeverity[severity] = code
	}
}

func TestNormalizeExitCode(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		code int
		err  error
		want int
	}{
		{"pass", TestPass, nil, TestPass},
		{"fail", TestFail, nil, TestFail},
		{"fail with error keeps the code", TestFail, boom, TestFail},
		{"pass with error", TestPass, boom, InternalError},
		{"unknown code", 42, nil, InternalError},
		{"negative code", -1, nil, InternalError},
		{"unknown code with error", 42, boom, InternalError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeExitCode(tt.code, tt.err); got != tt.want {
				t.Errorf("NormalizeExitCode(%d, %v) = %d, want %d", tt.code, tt.err, got, tt.want)
			}
		})
	}
}
