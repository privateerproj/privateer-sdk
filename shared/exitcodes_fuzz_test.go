package shared

import (
	"errors"
	"testing"
)

// FuzzNormalizeExitCode checks that whatever a plugin returns from Start, the
// host acts on a canonical code, and never on a pass that came with an error.
func FuzzNormalizeExitCode(f *testing.F) {
	for code := -2; code <= exitCodeCount+1; code++ {
		f.Add(code, false)
		f.Add(code, true)
	}
	f.Fuzz(func(t *testing.T, code int, withErr bool) {
		var startErr error
		if withErr {
			startErr = errors.New("start failed")
		}
		got := NormalizeExitCode(code, startErr)
		if !IsExitCode(got) {
			t.Fatalf("NormalizeExitCode(%d, %v) = %d, not a canonical code", code, startErr, got)
		}
		if withErr && got == TestPass {
			t.Fatalf("NormalizeExitCode(%d, error) = TestPass", code)
		}
		passWithErr := withErr && code == TestPass
		if IsExitCode(code) && !passWithErr && got != code {
			t.Fatalf("NormalizeExitCode(%d, %v) = %d, want the canonical code unchanged", code, startErr, got)
		}
	})
}

// FuzzMergeExitCode checks that merging the exit codes of a multi-plugin run
// always yields a canonical code, and that the order the plugins finish in
// cannot change the result: the merge is commutative, associative and
// idempotent, and never less severe than either input.
func FuzzMergeExitCode(f *testing.F) {
	for a := -1; a <= exitCodeCount; a++ {
		for b := -1; b <= exitCodeCount; b++ {
			f.Add(a, b, TestFail)
		}
	}
	canon := func(c int) int {
		if !IsExitCode(c) {
			return InternalError
		}
		return c
	}
	f.Fuzz(func(t *testing.T, a, b, c int) {
		ab := MergeExitCode(a, b)
		if !IsExitCode(ab) {
			t.Fatalf("MergeExitCode(%d, %d) = %d, not a canonical code", a, b, ab)
		}
		if ab != canon(a) && ab != canon(b) {
			t.Fatalf("MergeExitCode(%d, %d) = %d, which is neither input", a, b, ab)
		}
		if exitSeverity[ab] < exitSeverity[canon(a)] || exitSeverity[ab] < exitSeverity[canon(b)] {
			t.Fatalf("MergeExitCode(%d, %d) = %d is less severe than an input", a, b, ab)
		}
		if ba := MergeExitCode(b, a); ba != ab {
			t.Fatalf("MergeExitCode is not commutative: (%d, %d) = %d, (%d, %d) = %d", a, b, ab, b, a, ba)
		}
		if left, right := MergeExitCode(ab, c), MergeExitCode(a, MergeExitCode(b, c)); left != right {
			t.Fatalf("MergeExitCode is not associative for %d, %d, %d: %d vs %d", a, b, c, left, right)
		}
		if MergeExitCode(ab, ab) != ab {
			t.Fatalf("MergeExitCode(%d, %d) != %d", ab, ab, ab)
		}
	})
}
