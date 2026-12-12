# Testing a plugin

A plugin is mostly evaluation steps. Each step takes the payload your loader
builds and returns a result. You can test them in `go test` with a payload you
write by hand. You do not need `pvtr`, a config file or a real target.

This page uses a plugin made by `pvtr generate-plugin`. Its steps live in
`evaluation_plans/reusable_steps`, its steps map in `evaluation_plans`, its
payload in `data`, and its catalogs in `data/catalogs`.

## Test one step

A step is a plain Go function. Call it with a payload:

```go
package reusable_steps

func TestBucketsUseTrustedKeys(t *testing.T) {
	payload := data.Payload{
		TrustedKeys: []string{"key-1"},
		Buckets:     []data.Bucket{{Name: "backups", KMSKeyID: "key-9"}},
	}
	result, message, _ := BucketsUseTrustedKeys(payload)
	if result != gemara.Failed {
		t.Errorf("got %v %q, want Failed", result, message)
	}
}
```

This is enough for most step logic. It does not check that the step is mapped
to the right requirement, or that the requirement applies to your run. Test the
whole catalog for that.

## Test the whole catalog

`pluginkit/plugintest` runs your catalog with your steps map, the way
`pvtr run` would. Every step gets the payload you pass instead of what your
loader returns. Put the test in package `main`, which holds the embedded
catalogs:

```go
package main

import (
	"testing"

	"github.com/gemaraproj/go-gemara"
	"github.com/privateerproj/privateer-sdk/pluginkit/plugintest"

	"github.com/your-org/your-plugin/data"
	"github.com/your-org/your-plugin/evaluation_plans"
)

func TestObjStor(t *testing.T) {
	payload := data.Payload{
		TrustedKeys: []string{"key-1"},
		Buckets: []data.Bucket{
			{Name: "logs", KMSKeyID: "key-1", SoftDeleteDays: 30},
			{Name: "backups", KMSKeyID: "key-9", SoftDeleteDays: 1},
		},
	}
	r := plugintest.RunSuite(t, plugintest.Catalogs{FS: files, Dir: dataDir},
		"CCC.ObjStor", evaluation_plans.Suite_CCC_ObjStor, payload, plugintest.Options{})

	r.Expect(t, "CCC.ObjStor.CN01.AR01", gemara.Failed, `untrusted key "key-9"`)
	r.Expect(t, "CCC.ObjStor.CN03.AR01", gemara.Failed, "1 days")
}
```

`files` and `dataDir` are the variables `main.go` already passes to
`AddReferenceCatalogs`. The steps map is the one `main.go` passes to
`pluginkit.AddEvaluationSuiteTyped`.

`RunSuite` fails the test when:

* the catalogs cannot be read or parsed,
* the catalog id is not one of them,
* the catalog does not run,
* the steps map has a key that is not a requirement in the catalog.

The last one catches typos. Without it, a step under a misspelled id never
runs, and the requirement it was meant for reports Unknown.

## Check results

| Call | Use it to |
| --- | --- |
| `r.Expect(t, id, want, msg)` | Check one requirement's result, and that its message contains `msg`. Pass `""` to skip the message. |
| `r.Requirement(t, id)` | Get one requirement's `*gemara.AssessmentLog`, for any other check. |
| `r.Result()` | Get the result for the whole catalog, as `pvtr run` reports it. |
| `r.Golden(t, path)` | Compare every requirement with a golden file. |

`Expect` and `Requirement` stop the test when the requirement is not in the
results, and list the ids that are.

A step can return any `gemara.Result`. These four are the ones a step usually
returns:

* `gemara.Passed`
* `gemara.Failed`
* `gemara.NeedsReview`, when a person has to decide
* `gemara.Unknown`, when the step could not tell, for example because the
  payload is missing data

## Golden files

A catalog can have dozens of requirements. A golden file checks all of them at
once:

```go
r.Golden(t, "testdata/objstor.golden")
```

Create or update the file by setting `PLUGINTEST_UPDATE`:

```sh
PLUGINTEST_UPDATE=1 go test ./...
```

The file has one line per requirement: id, result and message, separated by
tabs and sorted. It has no timestamps, so it only changes when a result or a
message changes. Review the change in your diff like any other code. When the
results differ, the test lists the lines that changed.

## Applicability

Each requirement in a catalog lists the applicability values it applies to,
such as `tlp-green` or `tlp-red`. A run only evaluates the requirements that
match its `policy.applicability`. The others report Not Applicable, and their
steps do not run.

By default `RunSuite` uses every applicability value in your catalogs, so every
step runs. To test what a user with a narrower policy sees, set it:

```go
r := plugintest.RunSuite(t, catalogs, "CCC.ObjStor", steps, payload,
	plugintest.Options{Applicability: []string{"tlp-green"}})
r.Expect(t, "CCC.ObjStor.CN01.AR01", gemara.NotApplicable, "")
```

## Steps and loaders that read config

If your payload carries the config, or you want to test your loader, build the
config with `plugintest.Config`. Its argument is what the config file would
have under `vars`:

```go
cfg := plugintest.Config(t, map[string]any{"trusted-kms-keys": []string{"key-1"}})
payload, err := data.Loader(cfg)
```

A loader that calls a real service is still a loader that calls a real
service. Keep the calls behind a small interface you can replace in tests, and
keep the logic that turns responses into a payload in its own function.

## Limits

* `RunSuite` and `Config` set the SDK's global configuration for one test and
  reset it when the test ends. Do not use them in tests that call
  `t.Parallel()`.
* They turn off result files and logging. Nothing is written to
  `~/.privateer`.
* `RunSuite` runs one catalog per call. Call it once per catalog.
* `RunSuite` does not call your loader and does not use `AddCatalogs`. To
  test the plugin end to end, build it and run it with `pvtr run` against a
  real target.

## A full example

[`pluginkit/plugintest/example_plugin_test.go`](../pluginkit/plugintest/example_plugin_test.go)
is a small plugin with four steps and the test its author would write: one
step called directly, then the whole catalog with `Expect` and `Golden`. Run
it with:

```sh
go test ./pluginkit/plugintest -run TestExamplePlugin -v
```
