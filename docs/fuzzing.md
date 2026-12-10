# Fuzzing

The SDK reads a lot of input it does not control: catalogs and plugin indexes
from a registry, hub API responses, signature bundles, `plugins.json`, and
coordinates typed by users. Go's native fuzzing feeds each of those parsers
generated input and checks that it never panics and that the guarantees the
rest of the code relies on still hold.

## Running the fuzz targets

Run every target for 30 seconds each:

```bash
make fuzz
```

Set `FUZZTIME` to fuzz for longer, and `FUZZ` to run only the targets whose
name matches a regular expression:

```bash
make fuzz FUZZ=Catalog FUZZTIME=5m
```

To run a single target directly:

```bash
go test ./pluginkit -run '^$' -fuzz '^FuzzParseCatalog$' -fuzztime 60s
```

A plain `go test ./...` also runs every target, but only on its seed inputs,
so the seeds act as ordinary regression tests.

## Targets

| Target | Package | What it checks |
| --- | --- | --- |
| `FuzzParseCatalog` | `pluginkit` | A catalog decodes or errors; it never panics or exhausts the stack or memory |
| `FuzzParseCatalogCoordinate` | `pluginkit` | Accepted coordinates round-trip, and their cache paths stay under `catalogs/` |
| `FuzzParseCoordinate` | `internal/install` | Accepted plugin coordinates are valid, not reserved, round-trip, and their namespace/plugin-id path stays inside the binaries dir (the version is guarded at install time, in `pullVerifyInstall`) |
| `FuzzNormalizeVersion` | `internal/install` | Normalizing is idempotent and only strips a leading `v` |
| `FuzzPathInBinariesDir` | `internal/install` | Every accepted path resolves inside the binaries dir |
| `FuzzLoad` | `internal/manifest` | `plugins.json` loads or errors, and is stable across save and reload |
| `FuzzCompareVersions` | `internal/manifest` | Version ordering is reflexive, antisymmetric and transitive |
| `FuzzGetPluginDetails` | `internal/oci` | A hub response is accepted only when it is for the coordinate that was requested |
| `FuzzResolveRelease` | `internal/oci` | A hub response never resolves to a version other than the one asked for |
| `FuzzCatalogRelease` | `internal/oci` | A catalog release is matched by its exact tag |
| `FuzzVerifySignature` | `internal/verify` | No generated bundle passes the production signature check |
| `FuzzWalkVerifiedIndex` | `internal/verify` | The plugin digest walk refuses indexes whose blobs are missing |
| `FuzzWalkVerifiedCatalog` | `internal/verify` | The catalog digest walk refuses manifests whose layer is missing |
| `FuzzNormalizeExitCode` | `shared` | A host always acts on a canonical code, never a pass with an error |
| `FuzzMergeExitCode` | `shared` | Merging exit codes is canonical, commutative, associative and idempotent |

`CompareVersions` is only transitive among versions of one kind. It orders
two semver versions as semver and anything else lexically, so a mix such as
`10.0.0`, `5-bad!` and `9.0.0` has no consistent order.
`FuzzCompareVersions` skips mixed triples, and
`TestCompareVersionsMixedKindsNotTransitive` records the gap, which is tracked
in #459.

## In CI

The `Fuzz` workflow runs every target for 10 seconds on pull requests that
change Go code, as a smoke pass, and for 5 minutes each in a weekly scheduled
run. It can also be started by hand, choosing 1, 2 or 5 minutes per target.
When a target fails, or the job runs out of time, the workflow uploads the
failing inputs as the `fuzz-failures` artifact.

The pull request job is not meant to be a required check: its paths filter
skips pull requests that change no Go code, so a required check would stay
pending on them.

## When a target fails

Go writes the failing input to `testdata/fuzz/<FuzzName>/` in the package.
Rerunning the package's tests replays it:

```bash
go test ./pluginkit -run 'FuzzParseCatalog/<file name>'
```

Fix the bug, then commit the input file with the fix, so `go test` keeps
checking it as a regression test.

## Adding a target

Add a `Fuzz` function to a `_test.go` file in the package that owns the code.
Seed it with `f.Add` using real inputs and known edge cases, and assert the
properties callers rely on, not only the absence of a panic. `make fuzz` and
the CI workflow find new targets on their own.
