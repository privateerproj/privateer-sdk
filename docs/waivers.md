# Waivers

A waiver accepts one known finding until a date. A check then fails only on
findings that no live waiver covers, so a CI job can keep failing on new
problems while old ones are being fixed.

Waivers never change the results a run writes. They are applied when the results
are read.

The commands below are registered by a CLI with `harness.GetWaiverCmd`; they are
shown as `pvtr waiver`.

## Quick start

Write a waiver file, commit it, and check a run against it:

```yaml
# waivers.yml
version: 1
waivers:
  - id: W-1
    target: my-repo
    control: OSPS-AC-01
    reason: tracked in issue 12
    expires: "2027-01-14"
```

```sh
pvtr run || [ $? -eq 1 ]
pvtr waiver check                # exits 1 while anything is unwaived
pvtr waiver list                 # what is waived, and until when
```

Or let the CLI write the entry:

```sh
pvtr waiver add --target my-repo --control OSPS-AC-01 \
  --reason "tracked in issue 12" --days 30
```

## Starting on a project that already fails

Take a baseline of the current findings, review the file, and commit it:

```sh
pvtr run || [ $? -eq 1 ]
pvtr waiver baseline --reason "existing findings" --days 90
```

From then on the check fails only on new findings. With `--per-requirement` each
failing requirement is waived on its own, so a requirement that starts failing
later in an already waived control is still reported.

A baseline never renews an expired waiver. It adds nothing when part of the run
cannot be read or a target was left corrupted.

## The waiver file

Waivers are kept in `./waivers.yml`, or the file named by `--file`. Commit it so
that accepting a finding goes through review.

```yaml
version: 1
waivers:
  - id: W-1
    target: my-repo
    control: OSPS-AC-01
    reason: tracked in issue 12
    owner: '@alice'
    created: "2026-12-15"
    expires: "2027-01-14"
```

| Field | Required | Meaning |
| --- | --- | --- |
| `id` | yes | Unique name for the waiver |
| `target` | yes | Target name from the config, or `*` for all targets |
| `catalog` | no | Only waive the control in this catalog |
| `control` | yes | Control ID |
| `requirement` | no | Only waive this assessment requirement |
| `reason` | yes | Why the finding is accepted |
| `owner` | no | Who is responsible |
| `created` | no | Date the waiver was added |
| `expires` | yes | Last day it applies, `YYYY-MM-DD` in UTC |

Unknown keys are errors, so a misspelling cannot silently drop a field. The
commands that change the file rewrite it, and comments added by hand are lost.

## Who can waive

Whoever can change the waiver file. The SDK does not authenticate anyone, so use
your repository's review and ownership rules to control it.

## How findings are matched

- `failed` and `unknown` controls need a waiver. `--fail-on needs-review` also
  requires one for controls that need review.
- A waiver without `requirement` covers the whole control.
- Waivers with `requirement` cover a control only when together they cover every
  failing requirement in it.
- An expired waiver covers nothing. The finding is reported as `expired`.

## What cannot be waived

A waiver accepts a finding. These are not findings, and fail the check whatever
is waived:

- a target whose results cannot be read, or that started and wrote none;
- a target left corrupted, because a change could not be undone;
- a suite that failed with no control to show for it.

## Commands

| Command | Does |
| --- | --- |
| `pvtr waiver add` | Adds a waiver. Needs `--expires` or `--days` |
| `pvtr waiver baseline [directory]` | Waives every unwaived finding of a run |
| `pvtr waiver list` | Lists waivers and whether each is active or expired |
| `pvtr waiver remove <id>...` | Removes waivers |
| `pvtr waiver prune` | Removes expired waivers; `--dry-run` previews |
| `pvtr waiver check [directory]` | Applies waivers to a run |

## Limits and warnings

- `--max-days N` fails the check when a live waiver runs more than `N` days from
  today, so a risk cannot be accepted for longer than a policy allows. It is off
  by default.
- `--warn-days N` warns about waivers in use that expire within `N` days, so they
  can be renewed or the finding fixed before the check starts failing. The
  default is 14.
- A waiver that matched nothing in the targets that were checked is noted, so it
  can be removed. A waiver for a target or catalog that was not run is not
  reported, since it may still be needed.

## Using it in CI

A run exits 1 when a control fails, so let the check decide the outcome:

```sh
pvtr run || [ $? -eq 1 ]
pvtr waiver check --max-days 90
```

| Exit code | Meaning |
| --- | --- |
| 0 | Every finding is waived, or there are none |
| 1 | Unwaived or expired findings, a blocked target, or a waiver past `--max-days` |
| 3 | The results or the waiver file could not be read |
| 4 | A flag or argument is invalid |

`check` reads `yaml`, `json` and `gemara` output. SARIF has no control results,
so a target with only SARIF results is blocked rather than passed.

Use a results directory that holds one run. A directory reused between runs can
still hold an earlier file for a target that wrote none this time.

## From Go

The `waiver` package is internal while the file format settles, so other modules
cannot import it yet. A CLI adds the commands with one line:

```go
rootCmd.AddCommand(harness.GetWaiverCmd(writerFn))
```
