package shared_test

import (
	"errors"
	"fmt"

	"github.com/privateerproj/privateer-sdk/shared"
)

// codeName gives each canonical exit code a readable name for the examples.
func codeName(code int) string {
	switch code {
	case shared.TestPass:
		return "TestPass"
	case shared.TestFail:
		return "TestFail"
	case shared.Aborted:
		return "Aborted"
	case shared.InternalError:
		return "InternalError"
	case shared.BadUsage:
		return "BadUsage"
	case shared.NoTests:
		return "NoTests"
	}
	return fmt.Sprintf("unknown(%d)", code)
}

// The canonical exit codes are small consecutive integers, so a host can pass
// them straight to os.Exit.
func Example_exitCodes() {
	for _, code := range []int{
		shared.TestPass,
		shared.TestFail,
		shared.Aborted,
		shared.InternalError,
		shared.BadUsage,
		shared.NoTests,
	} {
		fmt.Println(code, codeName(code))
	}
	// Output:
	// 0 TestPass
	// 1 TestFail
	// 2 Aborted
	// 3 InternalError
	// 4 BadUsage
	// 5 NoTests
}

// IsExitCode tells a host whether a number a plugin sent back is one of the
// canonical codes.
func ExampleIsExitCode() {
	for _, code := range []int{shared.TestFail, shared.NoTests, -1, 42} {
		fmt.Println(code, shared.IsExitCode(code))
	}
	// Output:
	// 1 true
	// 5 true
	// -1 false
	// 42 false
}

// NormalizeExitCode is what a host applies to the (code, error) pair a
// plugin's Start returned. It never lets a plugin report a pass alongside an
// error, and it folds codes outside the canonical set into InternalError.
func ExampleNormalizeExitCode() {
	startErr := errors.New("could not reach the API")

	fmt.Println(codeName(shared.NormalizeExitCode(shared.TestPass, nil)))
	fmt.Println(codeName(shared.NormalizeExitCode(shared.TestFail, nil)))
	fmt.Println(codeName(shared.NormalizeExitCode(shared.TestPass, startErr)))
	fmt.Println(codeName(shared.NormalizeExitCode(shared.TestFail, startErr)))
	fmt.Println(codeName(shared.NormalizeExitCode(99, nil)))
	// Output:
	// TestPass
	// TestFail
	// InternalError
	// TestFail
	// InternalError
}

// MergeExitCode folds the outcome of each plugin in a multi-plugin run into
// one exit code for the whole run. The most severe outcome wins:
// TestPass < NoTests < TestFail < Aborted < BadUsage < InternalError.
func ExampleMergeExitCode() {
	results := []int{shared.TestPass, shared.NoTests, shared.TestFail, shared.TestPass}

	run := shared.TestPass
	for _, code := range results {
		run = shared.MergeExitCode(run, code)
	}
	fmt.Println("run:", codeName(run))

	// A code a plugin made up merges as InternalError, so it can never read
	// as a pass.
	fmt.Println("with 42:", codeName(shared.MergeExitCode(run, 42)))
	// Output:
	// run: TestFail
	// with 42: InternalError
}
