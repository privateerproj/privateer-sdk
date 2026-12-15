package harness

import "github.com/privateerproj/privateer-sdk/command"

// ExitCodeError is command.ExitCodeError: an error from a command that
// carries the process exit code the command wants. Aliased so harnesses keep
// one name for it while the type lives where commands can return it.
type ExitCodeError = command.ExitCodeError

// ExitCode returns the exit code for an error a command returned: 0 for nil,
// the code an ExitCodeError in its chain carries, and 1 otherwise. See
// command.ExitCode.
func ExitCode(err error) int { return command.ExitCode(err) }
