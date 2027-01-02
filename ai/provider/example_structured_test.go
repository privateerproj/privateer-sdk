package provider_test

import (
	"encoding/json"
	"fmt"

	"github.com/privateerproj/privateer-sdk/ai/provider"
)

// ParseStructuredOutput checks that what a model returned for a schema is valid
// JSON before a caller decodes it, and reports a failure as an invalid
// response for the provider.
func ExampleParseStructuredOutput() {
	raw, err := provider.ParseStructuredOutput("openai", `  {"result": "pass"}  `)
	fmt.Println(string(raw), err)

	_, err = provider.ParseStructuredOutput("openai", `Sure! Here is the JSON: {"result":`)
	fmt.Println(err)
	// Output:
	// {"result": "pass"} <nil>
	// openai structured response was not valid JSON
}

// ValidateStructuredSchema rejects a schema with no body before any request is
// made. No schema at all means plain text output and is accepted.
func ExampleValidateStructuredSchema() {
	fmt.Println(provider.ValidateStructuredSchema("openai", nil))

	err := provider.ValidateStructuredSchema("openai", &provider.Schema{Name: "verdict"})
	fmt.Println(err)

	ok := &provider.Schema{Name: "verdict", Value: json.RawMessage(`{"type":"object"}`)}
	fmt.Println(provider.ValidateStructuredSchema("openai", ok))
	// Output:
	// <nil>
	// structured output schema is required when schema is provided
	// <nil>
}

// FirstNonEmpty prefers one source of a value over a fallback, treating a blank
// string as missing.
func ExampleFirstNonEmpty() {
	fmt.Println(provider.FirstNonEmpty("", "  ", "req-from-body", "req-from-header"))
	fmt.Printf("%q\n", provider.FirstNonEmpty("", " "))
	// Output:
	// req-from-body
	// ""
}
