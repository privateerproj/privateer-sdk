# Planning a run

A plan shows what a run would evaluate for a target, without running it: which
catalogs it would evaluate, and for each requirement whether its steps would
run or, if not, the result it would get and why. It is the quickest way to
answer "why is this requirement Not Applicable?" or "why did nothing run?"
before a run, or without the credentials a run needs.

A plan reads the same config as a run (the config file, `PVTR_*` environment
variables and flags), loads the same catalogs and resolves the same imports.
It runs no loader, no step and no change, and writes no results or log file.

## From a plugin

Every plugin built with `command.NewPluginCommands` has a `plan` subcommand:

```sh
my-plugin plan --config config.yml --service my-repo
my-plugin plan --config config.yml --service my-repo --json
```

<!-- markdownlint-disable MD013 -->

```text
Plan for my-repo with my-plugin 1.2.3
Applicability: maturity-1, maturity_2 (no requirement uses maturity_2)
Requested catalogs: osps-baseline

openssf/osps-baseline@v2026.08.26 (requested as osps-baseline): 12 runs, 24 not applicable, 1 no steps, 0 invalid
  runs            OSPS-AC-01  OSPS-AC-01.01  checkMFA
  not applicable  OSPS-AC-03  OSPS-AC-03.01  applies to maturity-2, maturity-3; the run requests maturity-1, maturity_2
  no steps        OSPS-BR-07  OSPS-BR-07.01  the plugin has no steps for this requirement
  ...
```

<!-- markdownlint-enable MD013 -->

The `Applicability` line names any configured value no requirement uses, such
as a typo. A run only logs those as a warning.

## Statuses

<!-- markdownlint-disable MD013 -->

| Status | The run would | Result without steps |
| --- | --- | --- |
| `runs` | run the requirement's steps, which decide its result | |
| `not-applicable` | skip it: it applies to none of the configured applicability values | Not Applicable |
| `no-steps` | skip it: it applies, but the plugin has no steps for it, or one is nil | Unknown |
| `invalid` | fail it: the catalog entry cannot be judged (no applicability, or a control with no objective) | Failed |

<!-- markdownlint-enable MD013 -->

A catalog the run would select but could not evaluate, such as one with no
requirements, is shown with the error the run would give. Requested catalogs
the run would skip are listed with the reason: not found, or a duplicate of
other entries. An ambiguous entry is listed with the catalogs it matched, and
it stops the run unless other entries select every one of them.

## When the run would stop

When the run would stop before evaluating anything, the plan says why and
`plan` exits with an error. Examples are a config error, no requested catalog
the plugin offers, an ambiguous catalog entry, or an applicability that matches no requirement of a
requested catalog. For the last, the plan still lists the requirements, so it
shows what they apply to.

## From pvtr

The harness offers the same for every target through `harness.GetPlanCmd`,
which pvtr registers as `pvtr plan`. It plans each target `pvtr run` would run
(or only `--target`), as many at once as `concurrency` allows, by running each
target's plugin with `plan --json`, and prints the plans with totals, or with
`--json` as a JSON array. It exits with status 4 when a run would stop or a
plugin gives no plan, for example a plugin built with a privateer-sdk release
from before `plan`, which needs rebuilding.

## In Go

`EvaluationOrchestrator.Plan` returns the plan as a `pluginkit.Plan`, and
`pluginkit.WritePlanText` and `pluginkit.WritePlanJSON` print it. See
`ExampleEvaluationOrchestrator_Plan`.
