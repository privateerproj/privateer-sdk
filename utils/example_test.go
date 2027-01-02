package utils_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/privateerproj/privateer-sdk/utils"
)

// The *Ptr helpers take the address of a literal, which Go does not allow
// directly, so an optional field can be set in one expression.
func ExampleStringPtr() {
	type options struct {
		Region  *string
		Retries *int64
		Verbose *bool
	}
	opts := options{
		Region:  utils.StringPtr("eu-west-1"),
		Retries: utils.Int64Ptr(3),
		Verbose: utils.BoolPtr(false),
	}
	fmt.Println(*opts.Region, *opts.Retries, *opts.Verbose)
	// Output: eu-west-1 3 false
}

// FindString reports where a value first occurs, or -1 and false.
func ExampleFindString() {
	targets := []string{"alpha", "beta", "gamma", "beta"}

	index, found := utils.FindString(targets, "beta")
	fmt.Println(index, found)

	index, found = utils.FindString(targets, "delta")
	fmt.Println(index, found)
	// Output:
	// 1 true
	// -1 false
}

func ExampleStringSliceContains() {
	catalogs := []string{"osps-baseline", "ccc"}
	fmt.Println(utils.StringSliceContains(catalogs, "ccc"))
	fmt.Println(utils.StringSliceContains(catalogs, "CCC")) // case matters
	// Output:
	// true
	// false
}

// ReformatError prefixes a message for logging. Given arguments, it formats
// like fmt.Errorf; with none, it uses the message as-is.
func ExampleReformatError() {
	err := utils.ReformatError("could not read %s: %d bytes expected", "catalog.yaml", 512)
	fmt.Println(err)
	// Output: [ERROR] could not read catalog.yaml: 512 bytes expected
}

func ExampleReplaceBytesValue() {
	template := []byte("service: {{name}}, again {{name}}")
	fmt.Println(string(utils.ReplaceBytesValue(template, "{{name}}", "my-repo")))
	// Output: service: my-repo, again my-repo
}

// ReplaceBytesMultipleValues applies a strings.Replacer, so several
// substitutions happen in one pass and an inserted value is never replaced
// again.
func ExampleReplaceBytesMultipleValues() {
	replacer := strings.NewReplacer("{{org}}", "acme", "{{name}}", "{{org}}-scanner")
	fmt.Println(string(utils.ReplaceBytesMultipleValues([]byte("{{name}} by {{org}}"), replacer)))
	// Output: {{org}}-scanner by acme
}

// JSON indents its output for people. A value that cannot be encoded gives an
// empty result, not a panic.
func ExampleJSON() {
	fmt.Println(string(utils.JSON(map[string]any{"target": "my-repo", "passed": true})))
	// Output:
	// {
	//   "passed": true,
	//   "target": "my-repo"
	// }
}

// WriteFileAtomic writes to a temporary file beside the target and renames it,
// so a reader sees the old content or the new, whole, and a crash cannot leave
// half a file. It sets the permissions exactly, whatever the umask.
func ExampleWriteFileAtomic() {
	dir, _ := os.MkdirTemp("", "utils-example")
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "plugins.json")

	if err := utils.WriteFileAtomic(path, []byte(`{"plugins":{}}`), 0o644); err != nil {
		panic(err)
	}
	if err := utils.WriteFileAtomic(path, []byte(`{"plugins":{"a":1}}`), 0o644); err != nil {
		panic(err)
	}

	data, _ := os.ReadFile(path)
	entries, _ := os.ReadDir(dir)
	fmt.Println(string(data))
	fmt.Println("files left:", len(entries))
	// Output:
	// {"plugins":{"a":1}}
	// files left: 1
}

// WriteAllowed says whether a path can be written, with an error that names
// the path when it cannot.
func ExampleWriteAllowed() {
	dir, _ := os.MkdirTemp("", "utils-example")
	defer func() { _ = os.RemoveAll(dir) }()

	fmt.Println(utils.WriteAllowed(filepath.Join(dir, "results.yaml")))

	err := utils.WriteAllowed(filepath.Join(dir, "missing-dir", "results.yaml"))
	fmt.Println(err != nil, strings.HasPrefix(err.Error(), "[ERROR] Could not create or write to file"))
	// Output:
	// <nil>
	// true true
}

// CallerName names the function that called it, which logging helpers use to
// say where a message came from.
func ExampleCallerName() {
	fmt.Println(utils.CallerName(0))
	// Output: ExampleCallerName
}
