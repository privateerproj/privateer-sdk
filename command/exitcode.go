package command

import "errors"

// ExitCodeError is an error from a command that carries the process exit
// code the command wants, one of the shared exit codes. The CLI reads it with
// ExitCode when the command returns.
//
// It lives in this package rather than command/harness so a command
// implemented here can return one: harness imports command, not the other way
// around. harness.ExitCodeError is an alias.
type ExitCodeError struct {
	Code int
	Err  error
}

func (e *ExitCodeError) Error() string { return e.Err.Error() }

func (e *ExitCodeError) Unwrap() error { return e.Err }

// ExitCode returns the exit code for an error a command returned: 0 for nil,
// the code an ExitCodeError in its chain carries, and 1 otherwise, which is
// what the CLI exits with for any error today.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var coded *ExitCodeError
	if errors.As(err, &coded) {
		return coded.Code
	}
	return 1
}
