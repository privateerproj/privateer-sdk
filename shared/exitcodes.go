package shared

// Canonical exit codes. Defined here so command/ and pluginkit/ can both
// reference them without an import cycle.
const (
	TestPass = iota
	TestFail
	Aborted
	InternalError
	BadUsage
	NoTests
	exitCodeCount // add new codes above this line, and give each an exitSeverity entry
)

// Across multi-plugin runs the most severe outcome wins. Every exit code needs
// an entry here, because MergeExitCode treats a code with no entry as
// InternalError. NoTests ranks just above TestPass, so a plugin that returns NoTests
// never reads as a pass, while a real TestFail still wins over it.
var exitSeverity = map[int]int{
	TestPass:      0,
	NoTests:       1,
	TestFail:      2,
	Aborted:       3,
	BadUsage:      4,
	InternalError: 5,
}

// IsExitCode reports whether code is one of the canonical exit codes.
func IsExitCode(code int) bool {
	_, ok := exitSeverity[code]
	return ok
}

// NormalizeExitCode returns the exit code a host should act on, given what a
// plugin's Start returned. The plugin controls both values, so neither is
// taken at face value: a code outside the canonical set becomes InternalError,
// and so does TestPass paired with an error.
func NormalizeExitCode(code int, startErr error) int {
	if !IsExitCode(code) {
		return InternalError
	}
	if startErr != nil && code == TestPass {
		return InternalError
	}
	return code
}

// MergeExitCode returns whichever of prev and next is the more severe outcome,
// keeping prev on a tie. A plugin sends its exit code over RPC, so any int can
// arrive here: a code outside the canonical set merges as InternalError rather
// than scoring 0 and reading as TestPass.
func MergeExitCode(prev, next int) int {
	if !IsExitCode(prev) {
		prev = InternalError
	}
	if !IsExitCode(next) {
		next = InternalError
	}
	if exitSeverity[next] > exitSeverity[prev] {
		return next
	}
	return prev
}
