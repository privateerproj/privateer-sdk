package pluginkit_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"

	"github.com/gemaraproj/go-gemara"
	"github.com/privateerproj/privateer-sdk/pluginkit"
	"github.com/privateerproj/privateer-sdk/shared"
)

// APICallCounter counts the HTTP requests a plugin makes, so a benchmark run
// can report them. Wrap the client the plugin already uses.
func ExampleAPICallCounter() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	defer server.Close()

	counter := &pluginkit.APICallCounter{}
	client := counter.WrapClient(&http.Client{})

	for range 3 {
		resp, err := client.Get(server.URL)
		if err != nil {
			fmt.Println(err)
			return
		}
		_ = resp.Body.Close()
	}
	fmt.Println("API calls:", counter.APICallCount())
	// Output:
	// API calls: 3
}

// Payload shows the usual way to carry an APICallCounter: embed a pointer to
// it in the payload, and APICallCount is promoted onto the payload, which then
// satisfies APICallReporter.
type Payload struct {
	Owner string
	*pluginkit.APICallCounter
}

func ExampleAPICallCounter_embedded() {
	payload := Payload{Owner: "privateerproj", APICallCounter: &pluginkit.APICallCounter{}}

	var reporter pluginkit.APICallReporter = payload
	fmt.Println(reporter.APICallCount())

	// A payload built without a counter reports zero instead of panicking.
	var bare pluginkit.APICallReporter = Payload{Owner: "privateerproj"}
	fmt.Println(bare.APICallCount())
	// Output:
	// 0
	// 0
}

// Wrap decorates a single RoundTripper, for a client the plugin does not
// build itself. A nil base stands for http.DefaultTransport.
func ExampleAPICallCounter_Wrap() {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	counter := &pluginkit.APICallCounter{}
	transport := counter.Wrap(nil)

	req, _ := http.NewRequest(http.MethodHead, server.URL, nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		fmt.Println(err)
		return
	}
	_ = resp.Body.Close()
	fmt.Println(counter.APICallCount())
	// Output:
	// 1
}

// ExitCodeFor turns the result of Mobilize into the exit code a plugin's
// Start returns. A plugin calls it as:
//
//	err := orchestrator.Mobilize()
//	return pluginkit.ExitCodeFor(orchestrator, err), err
func ExampleExitCodeFor() {
	passed := &pluginkit.EvaluationOrchestrator{Evaluation_Suites: []*pluginkit.EvaluationSuite{
		{Name: "osps-baseline", Result: gemara.Passed},
		{Name: "ccc-storage", Result: gemara.NotApplicable},
	}}
	failed := &pluginkit.EvaluationOrchestrator{Evaluation_Suites: []*pluginkit.EvaluationSuite{
		{Name: "osps-baseline", Result: gemara.Passed},
		{Name: "ccc-storage", Result: gemara.NeedsReview},
	}}

	fmt.Println(pluginkit.ExitCodeFor(passed, nil) == shared.TestPass)
	fmt.Println(pluginkit.ExitCodeFor(failed, nil) == shared.TestFail)
	// Output:
	// true
	// true
}

// Errors from Mobilize decide the exit code before any suite result does: a
// mistake in the plugin itself, wrapped in ErrDevBug, is BadUsage, and any
// other error is InternalError.
func ExampleExitCodeFor_errors() {
	devBug := fmt.Errorf("%w: step registered for an unknown requirement", pluginkit.ErrDevBug)
	runtime := fmt.Errorf("%w: could not load payload", pluginkit.ErrRuntime)

	fmt.Println(pluginkit.ExitCodeFor(nil, devBug) == shared.BadUsage)
	fmt.Println(pluginkit.ExitCodeFor(nil, runtime) == shared.InternalError)
	fmt.Println(pluginkit.ExitCodeFor(nil, errors.New("anything else")) == shared.InternalError)
	// Output:
	// true
	// true
	// true
}

// checkBranchProtection is an assessment step written against a concrete
// payload type rather than an untyped any.
func checkBranchProtection(p Payload) (gemara.Result, string, gemara.ConfidenceLevel) {
	if p.Owner == "" {
		return gemara.Unknown, "no repository owner in the payload", gemara.Low
	}
	return gemara.Passed, "default branch of " + p.Owner + " is protected", gemara.High
}

// A TypedAssessmentStep is any func(T) (gemara.Result, string,
// gemara.ConfidenceLevel). Because it takes the payload type directly, the step
// needs no type assertion of its own and can be called on its own in a test.
func ExampleTypedAssessmentStep() {
	var step pluginkit.TypedAssessmentStep[Payload] = checkBranchProtection

	result, message, confidence := step(Payload{Owner: "privateerproj"})
	fmt.Println(result, confidence)
	fmt.Println(message)

	result, message, _ = step(Payload{})
	fmt.Println(result, "-", message)
	// Output:
	// Passed High
	// default branch of privateerproj is protected
	// Unknown - no repository owner in the payload
}

// FuncName gives the symbol name results record for a step. It only works on
// the function itself: a closure wrapping it would report the closure's name.
func ExampleFuncName() {
	fmt.Println(pluginkit.FuncName(checkBranchProtection))
	fmt.Println(pluginkit.FuncName(nil))
	// Output:
	// github.com/privateerproj/privateer-sdk/pluginkit_test.checkBranchProtection
	// <unknown function>
}
