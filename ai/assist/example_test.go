package assist_test

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/privateerproj/privateer-sdk/ai/assist"
	"github.com/privateerproj/privateer-sdk/ai/provider"
)

// cannedClient stands in for a provider: it answers every question with the
// same structured verdict. A plugin passes the client from ai.NewClient.
type cannedClient struct{ answer string }

func (c cannedClient) Analyze(_ context.Context, _, _ string, _ *provider.Schema) (*provider.AnalyzeResponse, error) {
	return &provider.AnalyzeResponse{
		JSON:     json.RawMessage(c.answer),
		Metadata: provider.ResponseMetadata{Provider: "openai", Model: "gpt-4o-mini", RequestID: "req-42"},
	}, nil
}

// Assist asks the model one question about some material and returns a verdict
// a step can fold into its result, plus the evidence that records exactly what
// was asked and answered.
func ExampleAssist() {
	client := cannedClient{answer: `{
		"result": "pass", "confidence": "high",
		"message": "The README documents how to install and run the tool",
		"explanation": "An Installation section and a Usage section are present.",
		"citations": ["README.md#installation"]
	}`}

	response, evidence, err := assist.Assist(context.Background(), client, assist.Question{
		Prompt:   "Does the project document how to install and use it?",
		Material: "# Tool\n## Installation\n...\n## Usage\n...",
	})
	if err != nil {
		panic(err)
	}

	fmt.Println(response.Summary())
	fmt.Println(response.GemaraResult(), response.GemaraConfidence())
	fmt.Println(evidence.Type, evidence.Id, evidence.Description)
	// Output:
	// [AI-Assisted] The README documents how to install and run the tool
	// Passed High
	// ai-assessment req-42 AI Assisted Review
}

// The evidence payload keeps the question and the provenance, so a reviewer can
// see what the model was shown and audit the answer without provider logs.
func ExampleEvidencePayload() {
	client := cannedClient{answer: `{"result":"fail","confidence":"medium","message":"No security policy found","explanation":"No SECURITY.md.","citations":null}`}

	_, evidence, err := assist.Assist(context.Background(), client, assist.Question{
		Prompt:   "Is there a security policy?",
		Material: "files: README.md, LICENSE",
	})
	if err != nil {
		panic(err)
	}

	payload := evidence.Payload.(assist.EvidencePayload)
	fmt.Println(payload.Prompt)
	fmt.Println(payload.Material)
	fmt.Println(payload.Provider, payload.Model, payload.RequestID)
	fmt.Println(payload.Response.Result)
	// Output:
	// Is there a security policy?
	// files: README.md, LICENSE
	// openai gpt-4o-mini req-42
	// fail
}

// Anything other than an explicit pass or fail needs a person: a model that
// answers "maybe" is never turned into a pass.
func ExampleResponse_GemaraResult() {
	for _, result := range []string{"pass", "fail", "needs_review", "maybe", ""} {
		fmt.Printf("%q -> %s\n", result, assist.Response{Result: result}.GemaraResult())
	}
	// Output:
	// "pass" -> Passed
	// "fail" -> Failed
	// "needs_review" -> Needs Review
	// "maybe" -> Needs Review
	// "" -> Needs Review
}

// The short message is capped at 160 characters and kept to one line, whatever
// the model sent, so it reads like every other assessment message.
func ExampleAssist_messageBudget() {
	long := ""
	for i := 0; i < 40; i++ {
		long += "word "
	}
	client := cannedClient{answer: fmt.Sprintf(`{"result":"pass","confidence":"low","message":%q,"explanation":"e","citations":null}`, "first line\n"+long)}

	response, _, err := assist.Assist(context.Background(), client, assist.Question{Prompt: "p", Material: "m"})
	if err != nil {
		panic(err)
	}
	fmt.Println(len([]rune(response.Message)), response.Message[:20])
	// Output: 160 first line word word
}

// A missing client is an error, not a silent pass: the caller folds it into
// the step's own result.
func ExampleAssist_noClient() {
	_, _, err := assist.Assist(context.Background(), nil, assist.Question{Prompt: "p", Material: "m"})
	fmt.Println(err)
	// Output: AI assessment skipped: no client configured
}
