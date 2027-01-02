# AI-assisted assessments

The `ai` package lets a plugin add an **AI-assisted follow-up** to an assessment
step: when a deterministic check is inconclusive, ask a model, and record its
answer as [go-gemara](https://gemara.openssf.org) `Evidence` that flows into the
plugin's normal `EvaluationLog` output. There is no separate evidence store or
file format — the AI answer lands in the assessment log alongside every other
piece of evidence.

The SDK provides two things:

- a provider-neutral **client** (`ai.NewClient`) that talks to a model,
  driven entirely by config so operators, not plugin authors, choose the
  provider, model, and credentials — see
  [The AI client contract](ai-client.md); and
- an **accelerator** (`ai.Assist`) that asks the model for a structured verdict
  against an SDK-owned schema and hands back a ready-to-record `gemara.Evidence`.

## Configuration

AI is opt-in, and `ai_provider` alone turns it on. When it is unset, empty or
`none`, `ai.NewClient` returns `(nil, nil)`, the other `ai_*` keys are ignored,
and a plugin should simply skip its AI-assisted paths. Keys set at the top level
of the config file are inherited into every target.

<!-- markdownlint-disable MD013 -->

| Config key | Env var | Default | Purpose |
| --- | --- | --- | --- |
| `ai_provider` | `PVTR_AI_PROVIDER` | -- | Turns AI on and selects the adapter: `openai` or `anthropic`. `none` turns AI off. |
| `ai_model` | `PVTR_AI_MODEL` | -- | Provider model id (e.g. `gpt-4o-mini`). |
| `ai_api_key` | `PVTR_AI_API_KEY` | -- | Provider credential. Optional when `ai_base_url` is set. |
| `ai_base_url` | `PVTR_AI_BASE_URL` | adapter default | Override endpoint (proxy, gateway, self-hosted). |
| `ai_timeout` | `PVTR_AI_TIMEOUT` | `30s` | Per-call timeout (Go duration string). |
| `ai_max_tokens` | `PVTR_AI_MAX_TOKENS` | `1024` | Response length cap. A reasoning model's hidden reasoning counts toward it, so raise it if answers come back cut off. |

<!-- markdownlint-enable MD013 -->

Example `config.yml`:

```yaml
ai_provider: openai
ai_model: gpt-4o-mini
# Prefer the env var PVTR_AI_API_KEY for the credential rather than the file.
targets:
  my-service:
    plugin: ossf/pvtr-github-repo-scanner
```

### Turning AI off for one target

Set `ai_provider` to `none` in the target's vars. It wins over the top level and
over `PVTR_AI_PROVIDER`, so the config file alone keeps that target away from a
model. The `PVTR_VARS_AI_PROVIDER` and `PVTR_TARGETS_<TARGET>_VARS_AI_PROVIDER`
environment variables are applied after the target's vars and do override it:

```yaml
ai_provider: openai
ai_model: gpt-4o-mini
targets:
  private-repo:
    plugin: ossf/pvtr-github-repo-scanner
    vars:
      ai_provider: none
```

The environment variables differ in what they override:

| Variable | Overrides |
| --- | --- |
| `PVTR_AI_PROVIDER` | The top-level `ai_provider` only. A target or `vars` block with its own provider keeps it |
| `PVTR_VARS_AI_PROVIDER` | The config file for every target |
| `PVTR_TARGETS_<TARGET>_VARS_AI_PROVIDER` | Everything, for that target, including `PVTR_VARS_AI_PROVIDER` |

To turn AI off for a whole run, such as a CI job that must not send repository
contents to a model, set `PVTR_VARS_AI_PROVIDER=none` and make sure no
per-target variable turns it back on. An empty `PVTR_AI_PROVIDER=` counts as
unset, so the config file's provider still applies.

### When the settings are wrong

A plugin checks the settings before it collects any evidence. When AI is on and
they cannot build a client, for example with no `ai_model`, an unknown provider
or an unreadable `ai_timeout`, the run stops with a `BAD_CONFIG` error. This
applies even to a plugin with no AI-assisted steps, because top-level `ai_*`
keys reach every target.

Two cases do not stop the run and are logged instead:

- `ai_*` keys are set but `ai_provider` is not, so they do nothing.
- AI is on with `ai_base_url` and no `ai_api_key`, so requests carry no
  credential. That suits a local model or a gateway that takes none. If yours
  needs one, check that the key reached the config.

### Endpoints without a key

A local model that speaks a supported API needs no credential. Put
`ai_base_url` in `~/.privateer/config.yml`, in `PVTR_AI_BASE_URL`, or in a file
you pass with `--config`: a `./config.yml` found in the working directory
cannot set it, at the top level or in a target's `vars`, so a checkout cannot
send your API key to a server of its choosing.

```yaml
ai_provider: openai
ai_model: llama3.1
ai_base_url: http://localhost:11434/v1
```

No `Authorization` or `x-api-key` header is sent when `ai_api_key` is empty.

## Adding an AI-assisted step

Build the client once at plugin startup and make it reachable from the payload
your steps receive:

```go
client, err := ai.NewClient(cfg)
if err != nil {
    return err
}
// Stash client on the payload (or a package variable) so steps can reach it.
// When AI is not configured, client is nil — guard for it in the step.
```

Then, in a `gemara.AssessmentStep`, fall back to the model only when the
deterministic check cannot answer. The step decides whether to record the
evidence and how the verdict folds into its result — `Assist` never calls
`AddEvidence` and never chooses the result for you.

<!-- markdownlint-disable MD013 -->

```go
// HasUserGuides passes when a user guide is declared in Security Insights, and
// otherwise asks the model to look for one before giving up.
func HasUserGuides(payload any) (gemara.Result, string, gemara.ConfidenceLevel) {
    p := payload.(*data.Payload)

    if p.Insights.Project.Documentation.DetailedGuide != "" {
        return gemara.Passed, "user guide declared in Security Insights", gemara.High
    }
    if p.AIClient == nil {
        return gemara.Failed, "no user guide declared in Security Insights", gemara.High
    }

    // Deterministic check was inconclusive: run the AI-assisted follow-up.
    response, evidence, err := ai.Assist(context.Background(), p.AIClient, ai.Question{
        Prompt:   "Does this repository document a user guide? Cite where you found it.",
        Material: p.Readme,
    })
    if err != nil {
        return gemara.Unknown, err.Error(), gemara.Undetermined
    }

    p.AddEvidence(evidence) // p embeds gemara.EvidenceCollector
    return response.GemaraResult(), response.Summary(), response.GemaraConfidence()
}
```

<!-- markdownlint-enable MD013 -->

For the payload to carry evidence, embed `gemara.EvidenceCollector` in it; the
`AssessmentLog` harvests whatever a step adds after the step runs:

```go
type Payload struct {
    gemara.EvidenceCollector
    AIClient ai.Client
    // ... your data ...
}
```

## The response and evidence

`Assist` requests an SDK-owned JSON Schema, so plugin authors never write one.
The parsed answer is `ai.Response`:

<!-- markdownlint-disable MD013 -->

| Field | Values | Notes |
| --- | --- | --- |
| `Result` | `pass` / `fail` / `needs_review` | `GemaraResult()` maps to `Passed` / `Failed` / `NeedsReview`. |
| `Confidence` | `low` / `medium` / `high` | `GemaraConfidence()` maps to the matching `gemara.ConfidenceLevel`. |
| `Message` | one sentence | What was found or missing. Guaranteed single-line, at most 146 runes (SDK-owned). |
| `Explanation` | free text | Verbose justification. Capped at `Question.MaxExplanationChars` (default 1500). |
| `Citations` | strings | Optional pointers to where support was found. |

<!-- markdownlint-enable MD013 -->

Anything other than an explicit `pass`/`fail` — including an unrecognized value
— maps to `NeedsReview` via `GemaraResult()`. An AI-assisted check therefore
**never silently passes a control**; the worst case is that a human is asked to
review.

The model is asked for two separately budgeted texts so the short one can be
the assessment message and the long one lives only in the evidence:

- `Message` is the step's message: use `response.Summary()`, which renders it
  as `[AI-Assisted] <message>` (e.g. `[AI-Assisted] No evidence found for when
  tests are run.`). The SDK requests and enforces a 146-rune raw message limit,
  leaving 14 runes for `[AI-Assisted] ` in the 160-rune final summary.
  `Summary()` also caps manually constructed responses at 160 runes.
- `Explanation` and `Citations` are the verbose record. They are already inside
  the returned `Evidence` payload — do not restate them in the message. Plugins
  that want a longer or shorter explanation set `Question.MaxExplanationChars`.

When `Assist` gets a usable structured response from the provider, it returns a
self-describing `gemara.Evidence`:

- `Type` is `ai-assessment`, marking the record as software-assisted rather than
  directly observed.
- `Payload` is an `ai.EvidencePayload` carrying the `Response`, the exact
  question asked (prompt and material), and provenance (provider, model,
  request id) — so a reviewer can see precisely what the model was shown and
  audit or reproduce the answer without provider-side request logs.
- `Id` is the provider's request id when it reports one. A provider that does
  not, as a local model or a gateway often does not, gets
  `ai-<UTC time to the nanosecond>-<sequence>`, which is unique within a run, so
  several AI-assisted steps never share an evidence id.
- `CollectedAt` is the time the answer was recorded, in UTC.
- `Description` is fixed to `"AI Assisted Review"`.

If `Assist` never got a response at all — nil client, a provider error, a nil
response, or an unparseable body — it returns a zero `Response`, a zero
`gemara.Evidence`, and a non-nil `error`. There is nothing to record as
evidence in that case; callers should fold the error into the step's own
result (see the example above) rather than looking for evidence.

Because the prompt and material are recorded verbatim in the evaluation output,
**never put secrets in `Question.Material`** — anything sent to the model also
lands in the results file. The SDK deliberately performs no redaction: a secret
that does not belong in a results file does not belong in a prompt to an AI
provider in the first place.

## Advanced: custom schemas

`Assist` covers the common pass/fail/needs-review case. When a step needs a
different structured answer, call the client directly with your own schema and
build the `gemara.Evidence` yourself:

```go
resp, err := client.Analyze(ctx, prompt, content, &ai.Schema{
    Name:   "my_schema",
    Strict: true,
    Value:  json.RawMessage(`{ "type": "object", ... }`),
})
```

See the `ai` package GoDoc for the full `Client`, `Schema`, and `AnalyzeResponse`
contract.
