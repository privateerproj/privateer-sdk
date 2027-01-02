package command_test

import (
	"errors"
	"fmt"

	"github.com/privateerproj/privateer-sdk/command"
)

// ExitCode turns what a command returned into the process exit code: 0 for no
// error, the code an ExitCodeError carries, and 1 for any other error.
func ExampleExitCode() {
	fmt.Println(command.ExitCode(nil))
	fmt.Println(command.ExitCode(errors.New("something failed")))
	fmt.Println(command.ExitCode(&command.ExitCodeError{Code: command.BadUsage, Err: errors.New("--days must be at least 1")}))
	// Output:
	// 0
	// 1
	// 4
}

// An ExitCodeError can be wrapped, and ExitCode still finds the code, so a
// command can add context on the way up without losing it.
func ExampleExitCodeError() {
	err := fmt.Errorf("reading results: %w", &command.ExitCodeError{
		Code: command.InternalError,
		Err:  errors.New("permission denied"),
	})
	fmt.Println(err)
	fmt.Println(command.ExitCode(err))

	var coded *command.ExitCodeError
	fmt.Println(errors.As(err, &coded), coded.Code == command.InternalError)
	// Output:
	// reading results: permission denied
	// 3
	// true true
}
