# Configuration

Privateer reads configuration from (highest precedence first): command-line
flags, `PVTR_*` environment variables, the config file (`config.yml`, found via
`--config` or `./config.yml` then `~/.privateer/config.yml`), then built-in
defaults.

A `./config.yml` found in the working directory cannot set `ai_base_url`,
`autoinstall`, `binaries-path`, `hub-url` or `require-signed-plugins`. Those
keys choose which plugin binaries get installed and run, which hub receives
your `pvtr login` token, and which server receives your AI provider key, and a
checkout you run in could ship its own `config.yml`. `ai_base_url` is ignored
in a target's `vars` too. Privateer takes them from
`~/.privateer/config.yml` instead, logs a warning naming each one it ignored,
and still lets a flag or `PVTR_*` variable override them. A working-directory
config may turn `require-signed-plugins` on, but not off. To use a file's
values for these keys, pass it with `--config` (or `PVTR_CONFIG`).

## Harness keys

These drive the harness (`pvtr install` / `uninstall` / `publish` / `run` /
`list`), not a plugin serving itself. Their flags sit on the CLI root, except
`--concurrency`, which only affects `pvtr run` (the flag also appears on plugin
binaries, which share the flag set, but a plugin serving itself ignores it).

<!-- markdownlint-disable MD013 -->

| Config key | Flag | Env var | Default | Purpose |
| --- | --- | --- | --- | --- |
| `hub-url` | `--hub-url` | `PVTR_HUB_URL` | `https://hub.grc.store` | Hub base URL. Registry host is discovered from it. |
| `autoinstall` | `--autoinstall` | `PVTR_AUTOINSTALL` | `false` | Auto-install missing plugins before `pvtr run`. |
| `require-signed-plugins` | `--require-signed-plugins` | `PVTR_REQUIRE_SIGNED_PLUGINS` | `false` | Refuse local installs, and have `pvtr run` and `pvtr benchmark` refuse plugins not recorded as signature-verified with a binary digest in `plugins.json`. Trusts `plugins.json`: anyone who can edit it can bypass this, so keep the binaries directory writable only by you. "Signed" means a valid signature from some identity: a first install where the hub declares no identity accepts any valid signer. With it on, `pvtr benchmark <path>` only accepts a binary installed in `plugins.json`. Fails closed: only `false`, `0` or unset turn it off, so `yes`, `on` or a typo turn it on. |
| `concurrency` | `pvtr run --concurrency` | `PVTR_CONCURRENCY` | `1` | Max plugins to run at once. `1` is sequential; `0` means one per CPU. Explicit values are capped at `100` or the CPU count, whichever is larger. Negative or non-integer values are rejected as bad usage. Above `1`, plugin console output may interleave. |
| `timeout` | `pvtr run --timeout` | `PVTR_TIMEOUT` | none | Stop a plugin that runs longer than this Go duration, such as `30m` or `1h30m`. `0` or empty means no limit. A target's own `timeout` wins over this one. See [Timeouts](#timeouts). |
| `binaries-path` | -- | `PVTR_BINARIES_PATH` | -- | Plugin install directory. Config/env only. |
| `benchmark` | -- | `PVTR_BENCHMARK` | `false` | Time the loader and every step; write `benchmark.json` next to results. Set by `pvtr benchmark`; env only for direct plugin runs. |
| `benchmark-payload-only` | -- | `PVTR_BENCHMARK_PAYLOAD_ONLY` | `false` | Time the loader only and skip assessment steps. Ignored unless `benchmark` is set. |

<!-- markdownlint-enable MD013 -->

`pvtr benchmark --json` writes the benchmark report to stdout and sends plugin
console output to stderr.

Benchmarks with the same `--write-directory` and `--target` run in turn so each
command reads its own report. The target directory keeps a `.benchmark.lock`
file alongside `benchmark.json`. A benchmark waiting for the lock can be
cancelled. Use an output filesystem that supports file locking.

Install and uninstall commands that share a `binaries-path` take turns updating
the manifest and its binaries. Privateer keeps a `.plugins.lock` file in that
directory for these updates. The operating system releases the lock when the
writer exits. An install or uninstall waiting for the lock can be cancelled.
Install and uninstall stop if the filesystem cannot provide the required file
lock, which can happen on some NFS mounts.

Example `~/.privateer/config.yml` (or a file passed with `--config`; a
`./config.yml` found in the working directory ignores `hub-url`,
`autoinstall`, `binaries-path` and `ai_base_url`):

```yaml
hub-url: https://hub.preview.grc.store
autoinstall: true
binaries-path: /opt/privateer/bin
targets:
  my-target:
    plugin: ossf/pvtr-github-repo-scanner
    version: 1.4.0   # optional; omit for the latest installed version
```

## Plugin keys

These are read by a plugin serving itself (`config.NewConfig`), not by the
harness. Keys marked *per target* can also be set on a target entry: a
non-empty target value wins over the top-level one. An explicit target
`invasive` value (`true` or `false`) overrides the top-level setting, and
`PVTR_INVASIVE` overrides both for every target. A `PVTR_INVASIVE` value that
is not a boolean turns `invasive` off. `vars` merges the two instead (see
[Plugin vars](#plugin-vars)).

<!-- markdownlint-disable MD013 -->

| Config key | Flag | Env var | Default | Purpose |
| --- | --- | --- | --- | --- |
| `write` | `--write` | `PVTR_WRITE` | `true` | Write result files. Disabling it does not disable log files. |
| `output` | `-o`, `--output` | `PVTR_OUTPUT` | `yaml` | Result format: `yaml`, `json`, `sarif`, `gemara`, `junit` or `markdown`. See [Results output](#results-output). |
| `include-payload` | `--include-payload` | `PVTR_INCLUDE_PAYLOAD` | `false` | Include the raw evaluated payload in the results (large; useful for tracing). A payload the output format cannot encode, such as one holding an HTTP client or a func, is left out with an error in the log, and the results are still written. |
| `write-directory` | `-w`, `--write-directory` | `PVTR_WRITE_DIRECTORY` | `evaluation_results` | Directory for the run's logs and results, under a directory named for the target. |
| `loglevel` | `-l`, `--loglevel` | `PVTR_LOGLEVEL` | `error` | `trace`, `debug`, `info`, `warn`, `error` or `off`. Per target. |
| `invasive` | -- | `PVTR_INVASIVE` | `false` | Let assessment steps apply and revert changes to the target. Changes are reverted after each catalog, the latest first, and also when a step panics or the run is interrupted, before the plugin exits. Per target. |
| `policy.catalogs` | -- | -- | -- | Control catalogs the target evaluates, in run order. Each entry is a full `<namespace>/<id>@<version>` coordinate, a bare `<namespace>/<id>` when the plugin declares one version of it, or a catalog id. An entry that names more than one version fails the run unless other entries name each of those versions; one the plugin does not have is logged as an error and skipped, as long as another entry matches. Required for a target. Per target. |
| `policy.applicability` | -- | -- | -- | Applicability values the target's requirements are matched against; a requirement listing none of them is not evaluated. Required for a target. Per target. |
| `vars` | -- | `PVTR_VARS_<KEY>` | -- | Plugin settings. A target's `vars` override the top-level ones, and `PVTR_TARGETS_<TARGET>_VARS_<KEY>` overrides one target. See [Plugin vars](#plugin-vars). |

<!-- markdownlint-enable MD013 -->

The `ai_*` keys a plugin reads are listed in [AI-assisted assessments](ai-assist.md).

If a plugin registers a nil step, `output: gemara` lists it as
`Assessment step is nil`. An applicable assessment with a nil step reports
`Unknown` with zero steps executed, including when benchmarking is enabled.

When two controls use the same requirement ID, they share the steps registered
for that ID. Each assessment reports its own catalog recommendation and any
validation failure for its own requirement, including for imported controls.

## Plugin vars

A plugin's settings are the `vars` of its target, on top of the top-level
`vars`. The environment overrides both: `PVTR_VARS_<KEY>` for every target and
`PVTR_TARGETS_<TARGET>_VARS_<KEY>` for one, with the key in upper case and `-`
and `.` written as `_`.

Var names match without regard to case. Viper stores the keys of a config
file in lower case, so a var written `apiToken` is kept as `apitoken`;
`config.Config`'s getters and a plugin's required vars still find it as
`apiToken`. A plugin that reads `Config.Vars` directly sees the lower case
name.

The type a value arrives as depends on where it was set. A YAML config gives
`2` as an int, a JSON config as a float64, a TOML config as an int64, and a
var set only in the environment gives the string `"2"`. Plugins read vars
through `config.Config`, whose `GetInt` reads a whole number from any of
these, and whose `GetBool` reads a bool or a string such as `true` or `0`. A
value that is not one of those, such as `2.5` for `GetInt`, reads as `0` or
`false`. `LookupInt` and `LookupBool` also report whether the value was there
and well formed, to tell an explicit `0` or `false` from a missing one.
`GetStringSlice`, `GetIntSlice`, and `GetBoolSlice` read lists decoded from
YAML, JSON, or TOML configs, returning `nil` if the key is missing, not a
slice, or contains any element of an unexpected type. A list can't come from
the environment: an env var that overrides a list var makes these return `nil`.

## Targets and the legacy `services` alias

`targets:` names the things a run evaluates. The `services:` key and the
`--service` / `-s` flag are legacy aliases kept for compatibility: `services:`
works exactly like `targets:`, and `--service` works like `--target`.

Resolution rules:

- An explicitly passed flag (`--target` or `--service`) always wins over
  `PVTR_TARGET` / `PVTR_SERVICE` env vars and config-file values, regardless
  of which alias it uses. Within the same source, `target` wins over `service`.
- A non-empty `targets:` map replaces `services:` entirely; the two maps are
  never merged. An empty or absent `targets:` falls back to `services:`.

Prefer `targets:` and `--target` in new configs. `--target` has no shorthand:
`-t` is the shorthand of the deprecated `--test-suites`, which has no effect,
so `-t my-target` prints a warning and does not choose a target.

### Timeouts

A plugin that stops responding holds `pvtr run` until something kills it.
`timeout` sets how long each plugin may run before pvtr stops it:

```yaml
timeout: 30m          # every target, unless it sets its own
targets:
  big-org:
    plugin: openssf/github-repo
    timeout: 2h       # this target may take longer
  quick-check:
    plugin: acme/scanner
    timeout: 0        # no limit for this one
```

The value is a Go duration (`45s`, `30m`, `1h30m`). A bare number such as
`30` has no unit and is rejected, as is a negative duration. `--timeout` and
`PVTR_TIMEOUT` set the top-level value; a target's own `timeout` wins over it,
as `loglevel` does. Every timeout is read before any plugin starts, so a
malformed one stops the run with a usage error.

When a plugin runs past its timeout, pvtr stops its process and logs which
target it was. That target exits `InternalError` and writes no results; the
other targets in the run still run. A stopped plugin cannot revert changes it
applied, so with `invasive` on, check the target afterwards.

`pvtr benchmark` uses the target's `timeout` too, and its own `--timeout`
overrides it. It exits the same way: `InternalError` when it stops the plugin,
and `BadUsage` for a malformed timeout.

### Targeted runs

When a target is set (via flag, env var, or config key), `pvtr run` is scoped
to that single target: only its plugin is validated, autoinstalled (when
`autoinstall: true`), and executed. The run prints the active target to its
output up front, so a scope inherited from an env var or config key is always
visible. Target names match config entries case-insensitively. Other entries
in the config are ignored entirely, so a shared config with a broken or
not-yet-installed entry does not block a targeted run. A target that names no
configured entry fails with an error listing the targets the config defines.
If writing the target announcement fails, or flushing the pre-execution output
fails after a successful install preflight, the run exits 3 before starting a
plugin. An install preflight error retains its existing exit status.

Without a target, a run covers every configured entry. Any plugins that are
requested but not installed are reported together in a single error; with
`autoinstall: true`, the install preflight still stops at the first plugin
that fails to install. `pvtr install --from-config` always installs the whole
config regardless of any target setting.

### Stopping a run

`harness.Run` stops when its context is done. For Ctrl-C or another signal
to stop a run this way, the harness has to cancel that context when the
signal arrives; a harness that exits on the signal instead stops nothing
here.

Once the context is done, no target starts, and the run exits `2` (Aborted)
unless it already had a worse result. A plugin that has not started its run
yet is stopped before it evaluates anything. A running plugin built with
this SDK is sent an interrupt: it finishes the control it is on, reverts its
invasive changes, writes the results it has, and exits Aborted. A catalog it
left partly evaluated is written with result `Unknown` (or `Failed`, if a
control that ran failed), never as a pass. A plugin built with an older SDK
ignores the interrupt and finishes its run. Windows cannot send the
interrupt, so there a running plugin finishes its run too.

A harness that is killed cannot send the interrupt. A plugin built with this
SDK notices within about a second that the harness is gone, stops the same way,
and its process exits. Its output is discarded from then on, but its log file
is still written.

When a terminal closes, it sends SIGHUP to the harness and its plugins. A plugin
built with this SDK treats that as an interrupt, unless SIGHUP is ignored, as
it is under `nohup`.

A harness that cannot wait can kill every plugin with
`hcplugin.CleanupClients`, but a killed plugin reverts nothing.

The `benchmark` command stops the same way when its command's context is
done: it starts no plugin run, or interrupts the running plugin and waits for
it, then exits `2` (Aborted) without a report, since an interrupted run has
no complete timings.

## Results output

`output` (`--output`, `PVTR_OUTPUT`, default `yaml`) picks the format a plugin
writes its results in, to `<write-directory>/<target>/<target>.<ext>`:

| `output` | File | Contents |
| --- | --- | --- |
| `yaml` | `.yaml` | The run's results, every catalog in one document. |
| `json` | `.json` | The same, as JSON. |
| `gemara` | `.yaml` | A list of gemara `EvaluationLog`s, one per catalog. |
| `sarif` | `.sarif` | SARIF 2.1.0, one run per catalog. |
| `junit` | `.xml` | JUnit XML, for CI systems that show test reports. |
| `markdown` | `.md` | A summary for people, in GitHub flavored Markdown. |

In `junit` output each catalog is a `<testsuite>` and each requirement a
`<testcase>`, named after the requirement, with `<target>.<control>` as its
classname, so a CI job that reads the reports of several targets keeps their
cases apart. Failed and Needs Review are a `<failure>`, Unknown is an
`<error>`, Not Applicable and Not Run are `<skipped>`, and Passed is a plain
testcase. A catalog that fails the run with no such case of its own, such as
one that could not run, gets one more case named after the catalog, with
`<target>.<catalog>` as its classname. A catalog that left its target in a
corrupted state gets that case too, as an `<error>` of type `corrupted-state`,
even if every requirement passed, along with a `corrupted-state` property and a
`<system-err>` line. So the report shows a failure or an error whenever a
catalog's result fails the run or its target was left corrupted. Each
requirement's case carries its text from the catalog, the step message, the
steps that ran, the recommendation and any evidence.

For example, GitLab reads the report with:

```yaml
pvtr:
  script: pvtr run --output junit
  artifacts:
    when: always
    reports:
      junit: evaluation_results/*/*.xml
```

The `markdown` summary opens with the plugin, the overall result, the
applicability and the date, and a table with one row per catalog and a count
per result. Each catalog then lists the requirements that fail the run
(Failed, Unknown and Needs Review, worst first) with the requirement's text,
the message and the recommendation, and folds the rest into a `<details>`
block. A catalog that fails the run with no such requirement, such as one that
could not run, says that it did not finish evaluating.

Text from the plugin and the catalog is escaped, so a message cannot break a
table, add markup, mention a user or team, or link to an issue with `#1`.
Invisible control and format characters are left out. A web address in a
message becomes a link to that address, unchanged.

The summary stays just under 1 MiB, GitHub's limit for one step's job summary.
When a run has more results than fit, the worst ones are kept and the last line
says how many were left out. This output writes only the summary: for a file
with every result, run with `yaml` or `json`. A pull request comment holds
65,536 characters, so a large summary has to be cut before it is posted as one.

For example, a GitHub Actions job can show it on the run's summary page:

```yaml
- run: pvtr run --output markdown
- if: always()
  run: cat evaluation_results/*/*.md >> "$GITHUB_STEP_SUMMARY"
```

The limit applies to everything a step writes, so a job with several large
targets needs a step for each.

## Publishing from CI

`pvtr publish` needs two independent tokens:

1. **Hub/registry bearer** — authenticates the push and `/sync`. Supplied via
   `PVTR_TOKEN` (or `pvtr login` for an interactive human). The hub decides
   which tokens it accepts.
2. **Sigstore signing identity** — the keyless Fulcio cert. Supplied via an OIDC
   token with audience `sigstore` in `SIGSTORE_ID_TOKEN`, or auto-detected in
   GitHub Actions. Resolved by clientkit's `keyless.Identity`.

CircleCI is unsupported for keyless signing: its OIDC audience is locked to the
org and cannot be `sigstore`. Provider-specific guidance for GitLab, Buildkite
and GCP is tracked in
[privateer-sdk#291](https://github.com/privateerproj/privateer-sdk/issues/291).

### GitHub Actions

In GitHub Actions both tokens come from the workflow's OIDC provider, so there
is no secret to store. Grant `id-token: write` on the publish job only, not at
the workflow level, so no other job in the workflow can mint tokens for your
repository.

- `PVTR_TOKEN` is a GitHub OIDC token minted for the hub's CI audience. The hub
  lists that audience as `ci_audience` at
  `<hub-url>/.well-known/grc-store-configuration`. The hub accepts the token
  only if your repository is a trusted publisher for the plugin's namespace
  (the `Publisher` set in the plugin's `main.go`).
- The signing token needs no step. When `SIGSTORE_ID_TOKEN` is unset,
  `pvtr publish` detects GitHub Actions and requests its own token with
  audience `sigstore`.

The publish job, trimmed to the parts that matter:

```yaml
permissions: {}

jobs:
  publish:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      id-token: write
    env:
      PVTR_HUB_URL: https://hub.grc.store
    steps:
      # checkout, setup-go, install pvtr, goreleaser build
      - name: publish
        run: |
          set -euo pipefail
          audience=$(curl -fsSL "${PVTR_HUB_URL}/.well-known/grc-store-configuration" | jq -er '.ci_audience // empty')
          audience_uri=$(jq -rn --arg a "$audience" '$a|@uri')
          PVTR_TOKEN=$(curl -fsSL \
            -H "Authorization: bearer ${ACTIONS_ID_TOKEN_REQUEST_TOKEN}" \
            "${ACTIONS_ID_TOKEN_REQUEST_URL}&audience=${audience_uri}" | jq -er '.value // empty')
          echo "::add-mask::${PVTR_TOKEN}"
          export PVTR_TOKEN
          pvtr publish
```

Generated plugins ship the full workflow as
[`publish-plugin.yaml`](https://github.com/privateerproj/plugin-generator-templates/blob/main/.github/workflows/publish-plugin.yaml).
It runs only on `workflow_dispatch` on purpose: the first successful publish
pins the plugin's signer identity to that workflow file, so every later
publish has to come from the same file.

### Staging and sync

`pvtr publish` pushes the plugin to its staging repository,
`staging/<namespace>/plugins/<id>`, and then calls plugin sync. The hub checks
the staged copy, copies it into the served `<namespace>/plugins/<id>` and
lists the version; only the hub writes the served repository. Sync copies
every new binary through the hub, so it can take a few minutes.

| Sync answer | What happened | What to do |
|---|---|---|
| `413 body_too_large` | The version is over 512 MiB of distinct blobs or 64 blobs. The hub deleted the staged upload. | Shrink the build, then publish again. |
| `409 plugin_version_immutable` | The version is already published with different content. The hub deleted the staged upload. | Publish a new version. |
| `503` | No promotion slot is free, or the hub could not finish the copy. pvtr waits and retries a `503` that carries `Retry-After`, up to 12 times, before it stops. | Re-run the publish. The staged upload is kept for about 24 hours. |
| No answer | The copy was cut off, for example by a hub restart. | Re-run the publish. |
