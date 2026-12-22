# Try a decision model on CPU

Palier can ask a [System One server](https://api.typesafe.ai/docs) to classify release notes. The existing LLM still builds the plan and handles the second look with full notes. Keep the LLM configured, including when both models run locally.

| `PALIER_PLANNER` | Who reads new notes | Who proposes the plan |
|---|---|---|
| `llm` (default) | The existing reader. No decision requests. The existing versions-only behavior still applies without AI. | Existing planner |
| `shadow` | Both readers in parallel. Only the LLM digest reaches the planner. | Existing LLM |
| `hybrid` | Palier reuses independently verified decisions and sends every other note in full to the LLM. | Existing LLM |

**Start with a one-off plan.** Shadow changes how Palier measures note reads. A running daemon in shadow mode can still apply LLM plans under its usual automatic policy. The command below only computes a plan.

## Compare three runs

Build this branch from the repository root. An upstream image does not contain these options.

```sh
docker build -f deploy/Dockerfile -t palier:decision-trial .
```

In the directory of your existing Palier Compose project, save this override as `compose.trial.yaml`. The base file should already point Palier at a working LLM, such as a [local Ollama server](local-model.md), and mount the stack files at their host paths. The override uses a separate SQLite volume and adds a CPU [Ollaya](https://ollaya.dev/docs/typesafe-compatibility) service without publishing a host port.

```yaml
services:
  palier:
    image: palier:decision-trial
    environment:
      PALIER_AI_CONCURRENCY: "1"
      PALIER_DECISION_URL: http://ollaya:11435/v1
      PALIER_DECISION_MODEL: decima:small
      PALIER_DECISION_CONCURRENCY: "1"
      PALIER_LISTEN: ""
      PALIER_WEBHOOK_URL: ""
      PALIER_WEBHOOK_SECRET: ""
    volumes:
      - decision-trial:/var/lib/palier
  ollaya:
    image: ghcr.io/ollaya-dev/ollaya:0.18.0
    environment:
      OLLAYA_DEVICE: cpu
      OLLAYA_THREADS: "4"
    volumes:
      - ollaya-models:/home/ollaya/.ollaya

volumes:
  decision-trial: {}
  ollaya-models: {}
```

The example assumes the default Compose network and data path. If your project uses a custom network or `PALIER_DATA_DIR`, adjust those before running. Replace `outline` with a stack that has an available update. Run only the Ollaya service persistently.

```sh
trial_compose() {
  docker compose -f compose.yaml -f compose.trial.yaml "$@"
}
trial_compose up -d --no-deps ollaya
trial_compose exec -T ollaya ollaya pull decima:small
for mode in llm shadow hybrid
do
  trial_compose run --rm --no-deps -T -e PALIER_PLANNER="$mode" \
    palier plan outline --once --json > "$mode.json" 2> "$mode.log" || break
done
```

The first run of each mode uses separate plan and digest keys. Repeat to measure cache hits. Keep the note set, target versions and LLM the same. A warm model and a warm Palier cache measure different things. Stop the test server with `trial_compose stop ollaya`. Returning to `PALIER_PLANNER=llm` disables the new reader.

For hosted Jev, set `PALIER_DECISION_URL=https://api.typesafe.ai/v1`, a model available to your account and a dedicated `PALIER_DECISION_KEY`. Skip the local Ollaya service. The endpoint receives untrusted note text, which can include private release notes and documentation. Palier sends no Compose files or LLM key to that endpoint. The original LLM still receives Compose files and the digests, plus full notes when required. An OpenJev deployment needs an adapter that implements the same System One contract.

## Read the results

Check the plan and the JSON logs before considering automatic use. Compose can interleave status lines on stderr.

```sh
jq '{source, incomplete: .plan.incomplete, suspicious: .plan.suspicious,
     steps: [(.plan.steps // [])[] | {changes, risk, facts}]}' hybrid.json
jq -R 'fromjson? | select(.msg == "AI request" or .msg == "notes analyzed"
  or .msg == "decision summary" or .msg == "shadow disagreement"
  or .msg == "plan computed" or .msg == "plan cache hit")' hybrid.log
```

- `AI request` gives the stack, stage (`read`, `propose`, `refine`), duration and token usage when available. Anthropic cache reads and writes appear separately. Missing counters mean unknown. Compute the wall time from `notes analyzed` and `plan computed` because requests may overlap.
- `reading release notes` counts new and known notes after deduplication. `decision note` shows calls, tokens, duration and the reason a note needs an LLM. Zero calls means a local check already required the full read.
- `decision summary` counts reusable notes and escalations among new notes. In shadow these are hypothetical. `shadow_missed` counts LLM facts without the same predicted category on a passage containing their quote. Multiline quotes can count as misses. Inspect `shadow disagreement` and the source notes. Both models can miss a change.
- A plan cache hit skips both models. Mode, endpoint, model name and reader revision separate caches. Use distinct versioned model names when changing weights behind an alias. Cached full LLM reads remain usable after a decision server outage.

A decision model can cost more time than it saves on complex notes. If `propose` or `refine` dominates, changing the reader alone will have little effect. On a small CPU, compare one concurrent LLM read against the default four.

## When Palier reuses a digest

The decision client sends two named questions to `POST /v1/systemone` per evaluated passage. One chooses a fact category, routine change or unknown. The other estimates whether the text tries to steer an AI. Go selects the evidence from the original lines. Model output never supplies an operation, a version, a quote or a command.

Every nonblank line must match a supported whole statement, optionally preceded by a Markdown bullet. Examples include `Updated French translations.`, `Security fix for CVE-2026-1234.`, `The OLD_SECRET environment variable is deprecated.` and `Requires PostgreSQL 16 or later.` The minimum-version rule also recognizes MySQL, MariaDB and Redis. Every prediction must agree with the rule, have confidence of at least 0.80 and an injection score of at most 0.15. These are conservative experimental cutoffs. The original 20–1,000 character quote limits and source checks apply to facts.

Any other text, including a migration, a condition, a heading, a table or documentation, requires a full LLM read in hybrid mode. The same applies to conflicting versions, uncertainty, HTTP errors, truncation or a malformed answer. Palier discards partial facts. Suspicious passages flagged in hybrid mode remain attached through the full read and prevent automatic application. Shadow warnings stay in logs only.

Shadow reads keep the preceding heading as context and split long lines into 800-character windows with a 64-character overlap. A split line or more than 32 passages makes the note ineligible for reuse. The actual context limit depends on the server and includes the questions. Keep enough context on your LLM for the longest note.

The plan source remains `ai`. Palier still runs its security ordering, validation, retry, automatic policy and rollback logic. If the required LLM read or initial proposal fails, the existing incomplete plan blocks application. There is no autonomous decision-only mode.

## Reproduce the checks

```sh
go test ./...
go test -race ./...
go test -bench BenchmarkRead -benchmem ./internal/decision
```

The benchmark uses a simulated HTTP server. For real CPU timing, run a separate Ollaya daemon with the chosen model already pulled, reachable from the test process. This optional test sends only synthetic examples.

```sh
PALIER_TEST_OLLAYA_URL=http://127.0.0.1:11435/v1 \
PALIER_TEST_OLLAYA_MODEL=decima:small \
go test -count=1 -v -run '^TestOllayaCorpus$' ./internal/decision
```

On one CPU run with Ollaya 0.18.0 and four threads, `decima:small` matched 10 of 13 labeled categories. A separate injection example triggered a warning. Only 3 of 14 notes qualified for reuse. This small corpus tests the routing rules. Measure actual stacks before estimating token or time savings.

To exercise the complete planning path with a real OpenAI-compatible LLM as well, start both servers on loopback. The following comparison creates a temporary SQLite database per mode, writes a synthetic Compose file, plans three patch releases, and prints the timings and validation results. It requires no Docker socket. Use keyless local endpoints for this test.

```sh
PALIER_TEST_OLLAYA_URL=http://127.0.0.1:11435/v1 \
PALIER_TEST_OLLAYA_MODEL=decima:small \
PALIER_TEST_CHAT_URL=http://127.0.0.1:11434/v1 \
PALIER_TEST_CHAT_MODEL=qwen3:8b \
go test -timeout 45m -count=1 -v -run '^TestLocalDecisionPlan$' ./cmd/palier
```

Check the number of steps and the incomplete reasons for each run. A successful response from an LLM can still produce a refused plan.

## CPU example with real servers

One run of the three-note test used Qwen2.5 1.5B Instruct Q4_K_M through llama.cpp build 13588 (five threads, 8,192 context, prompt caching off) and Ollaya 0.18.0 with `decima:small` (four threads). The servers were warm and each mode started with an empty database. The table covers **note reading only**.

| Mode | Wall time | LLM reads | LLM input / output tokens | Decision input / output tokens |
|---|---:|---:|---:|---:|
| `llm` | 27.35 s | 3 | 1,866 / 452 | 0 / 0 |
| `shadow` | 25.03 s | 3 | 1,866 / 452 | 941 / 0 |
| `hybrid` | 8.53 s | 1 | 621 / 139 | 626 / 0 |

Hybrid reused the translation update and the CVE fix. The mobile UI fix went to the LLM in full. Shadow still made every LLM call. Treat differences in its timing as run-to-run variation. Each model counts tokens with its own tokenizer.

**No mode produced an applicable plan with this small LLM.** In both `llm` and `shadow`, Qwen reached the server's 3,600-token output limit during proposal. In `hybrid` the first proposal took 23.49 s and omitted `recreate` after `set_image`. Validation triggered a second request with all three notes. It hit the same output limit after 168.93 s. The plan remained incomplete.

| Mode | Total time including proposal and retries | All LLM input / output tokens |
|---|---:|---:|
| `llm` | 199.50 s | 4,079 / 4,052 |
| `shadow` | 195.09 s | 4,079 / 4,052 |
| `hybrid` | 200.96 s | 4,902 / 4,018 |

Here the retry consumed the time saved on note reading and increased total LLM input. The optional comparison fails a mode if its LLM cannot produce a plan eligible under the `all` policy. It never applies anything. Use a stronger planner if the proposal stage consistently fails.
