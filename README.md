# Operator

Operator is a playground for testing when a local model can answer a question and when a second attempt in the cloud is worth the extra time and cost.

Operator is a general-purpose terminal chatbot for Windows, macOS, and Linux. It keeps a local Ollama model warm, evaluates its answer, and calls an OpenAI-compatible cloud model when the local answer needs a second attempt. Both providers run through Microsoft Agent Framework for Go.

## What architecture are we testing?

Operator tests a **local-first, two-stage model cascade**. The routing decision happens *after* the local model answers. For example, if a local draft ends at its output limit, validation triggers a cloud request even if the generated tokens had high probabilities. The cloud receives the original question and accepted conversation history. The user sees one answer, and that answer becomes the context for the next turn.

The experiment asks **how often can the local model handle a turn, and what latency and cloud cost buy a useful escalation?** Raising the threshold makes it harder to accept a local draft. The benchmark measures that trade-off against examples labeled by the reviewer. A score of 0.8 is a routing signal on a 0–1 scale. Establishing factual accuracy requires a separate evaluation of the answers. [Architecture and scoring details](docs/architecture.md)

## Run with Aspire

Install Go 1.26+ and the Aspire 17.0.1 CLI. The default Docker profile requires a running Docker-compatible container runtime. For native Ollama, configure the executable as described below. Start the AppHost from the repository root. [Go downloads](https://go.dev/dl/) · [Aspire installation](https://aspire.dev/get-started/install-cli/)

```sh
aspire start
```

Open the dashboard URL printed by `aspire start`.

1. In **All resources**, find **operator** and select **Start** (the play button).
2. Select the **operator** resource, then open its **Terminal** tab.
3. Type a question and press Enter. Use `/exit` to end the chat.

By default the AppHost starts Ollama in Docker and provisions the configured model in the `operator-ollama-models` volume. Operator waits for the model before opening the chat prompt. Later launches reuse the cached weights. To start and attach from a shell, run `aspire resource operator start` followed by `aspire terminal attach operator`. [Aspire resource terminals](https://aspire.dev/dashboard/terminals/)

To use the Apple GPU on a Mac, install native Ollama, make the `ollama` executable available on the AppHost's `PATH`, and set the following in the root `operator.yaml`. Restart the AppHost to apply the change. Aspire starts `ollama serve` and provisions the chosen model. Its native server needs port 11434 available, so quit any separately running Ollama server first. Native Ollama uses its host model store, which can be selected by setting `OLLAMA_MODELS` before launching Aspire. The default `local.hosting: docker` uses the named Docker volume. [Ollama on macOS](https://docs.ollama.com/macos)

```yaml
local:
  hosting: native
  model: llama3.2:3b
```

Set `local.model` to `llama3.2:3b` (the default) or `qwen3.5:4b` to try either model with your chosen hosting mode. Aspire provisions the startup model when the AppHost starts. During a chat, use `/local MODEL` to switch to any installed model on the same Ollama endpoint. A local generation benchmark on an Apple M3 Pro measured 54.8 tokens/s for native Llama, 15.9 for Docker Llama and 36.7 for native Qwen. [Benchmark methods and results](docs/local-model-benchmark.md)

JetBrains Mellum 2.1 Instruct is another tested local model. Its native Go coding trial returned a function that passed eight checks. [Mellum configuration, results and reproduction steps](docs/benchmarks/mellum-terminal.md)

For cloud escalation, run `aspire secret set OPENAI_API_KEY` and enter the key at the prompt, or set the environment variable named by `cloud.key_env` before starting Aspire. If the AppHost is already running, restart it to apply the credential. The AppHost passes the secret to Operator at launch. You can also start without a key and type `/local` before your first question. The default cloud model is `gpt-5.4-mini`. Automatic and cloud-only modes send the current query, pinned note and selected recent conversation to the cloud when they use it.

```sh
aspire describe
aspire logs local-model
aspire stop
```

### Inside the Aspire dashboard

The resource list shows Ollama, the local model, Operator, the external cloud endpoint and the on-demand benchmark.

![Aspire resource list showing Ollama and the local model running, Operator running, and the benchmark waiting to start](docs/images/aspire-resources.png)

In the terminal below, Operator answered a multiplication question locally. The footer shows the routing decision, evaluation time and token counts for that turn.

![Operator answering 17 times 3 with 51 in the Aspire terminal, followed by the local routing decision and timings](docs/images/aspire-terminal.png)

### Repository layout

| Path | Purpose |
| --- | --- |
| `aspire.config.json` | Root entry point, pinned hosting packages and dashboard profile. |
| `aspire-apphost/` | Go AppHost module defining Ollama, model provisioning, the external cloud API, the chat terminal and the on-demand benchmark. Aspire regenerates its SDK with `aspire restore`. |
| `cmd/operator/` and `internal/` | Go CLI and inference implementation. |
| `config/` | YAML defaults, validation and loading shared by the CLI and AppHost. |
| `examples/` and `docs/` | Benchmark data and architecture documentation. |

## Configuration

Copy [the example YAML](config/example.yaml) to `operator.yaml` at the repository root. Restart Aspire after changing the local model so it can provision the new weights. Standalone runs also accept `-config path/to/file.yaml`. With no file, the CLI uses the embedded example. Partial files override defaults. Unknown fields and invalid weights or thresholds produce a startup error. Paths in the configuration resolve against the working directory.

```yaml
mode: local
local:
  model: llama3.2:3b
  endpoint: http://localhost:11434
  keep_alive: "-1"
  timeout: 90s
threshold: 0.75
history_turns: 8
```

- **Residency.** In local and auto modes, startup sends an empty generate request. Every Ollama request renews `keep_alive`. The default `"-1"` requests indefinite residency. Use a positive duration such as `30m` to allow idle unloading. Model files persist in the named Docker volume or the native host model directory across AppHost restarts. A preload error is displayed, and the next local request tries the model again. [Ollama FAQ](https://docs.ollama.com/faq)
- **Cloud endpoint.** Supply a Chat Completions API base URL, including any required `/v1` prefix. Set `cloud.key_env` to the variable containing the API key. Use an empty variable name for an endpoint that permits anonymous access.
- **Evaluation.** Configure strategy names and weights in `strategies`. Validation runs first. For example, a procedure that tells the reader to use an undefined numbered step escalates in automatic mode. When self-evaluation is enabled, a failed or uncertain review also escalates, even if the token scores are high. A list in your configuration replaces the default strategy list. Removing `self` avoids the second local model call.
- **Pricing.** Set input and output USD rates per million tokens under the configured cloud model name. The example uses standard text-token rates for its default model. Estimates apply the configured input rate to all prompt tokens. Discounts and provider-specific billing adjustments can change the invoice. [OpenAI model pricing](https://developers.openai.com/api/docs/models/gpt-5.4-mini)
- **Storage.** Chats start in temporary memory. Choosing a named session saves its accepted exchanges and pinned note in local SQLite as plaintext. SQLite also stores inference metadata across launches. The default location is `operator/history.sqlite3` under Go’s OS-specific user configuration directory. Set `database` to choose a path.
- **Observability.** Set `logging.file` and `logging.level` for JSON lifecycle logs. Set `telemetry.trace_file` to write OpenTelemetry JSON spans. Under Aspire, spans also go to the dashboard via OTLP/gRPC. Both file outputs are disabled by default. Prompt and answer text stay out of the application’s metadata fields.

## Switching models during a chat

Open `/models` to see **Auto**, **Local** and **Cloud**, the selected model IDs and installed Ollama models. The list marks the startup mode as **default** and the current mode as **active**. Auto is the built-in default. It tries the selected local model first and sends the request to the selected cloud model if local inference or evaluation fails, or if the routing score is missing or below your threshold. Type `/models auto` or `/auto` to return to automatic routing with your current model choices. These commands work in the Aspire terminal and the standalone CLI.

```text
/models
/local llama3.2:3b
/local qwen3.5:4b
/cloud gpt-5.4-mini
/auto
```

Each selection applies to the next question in the same conversation. A local switch preloads the requested model and uses it for both answers and self-evaluation. If loading fails or you cancel with Ctrl+C, the previous selection stays active. To add a missing model, pull it on the Ollama server shown by `/models`.

A cloud switch selects a model ID on the configured OpenAI-compatible endpoint. The next cloud request checks access. With the selections above, `/auto` tries Qwen first and escalates to the selected cloud model when needed. Model choices last for the running CLI; YAML supplies the defaults on the next launch. Add pricing under the selected cloud model ID to see cost estimates.

## Conversational agent memory

Start a named session in the Aspire terminal with `/session trip`, or launch the CLI with `go run ./cmd/operator -session trip`. For example:

```text
/session trip
/note We are traveling by train and prefer short replies.
Which cities would make a good first stop?
```

Open `/session trip` on a later launch to continue. Each request reserves space for your question and pinned note, then includes recent complete exchanges within `history_turns` (default 12) and `context_bytes` (default 12,000 UTF-8 content bytes). Provider formatting and evaluation use additional context. An oversized question or note produces a message before inference.

**Automatic compaction** runs locally when older exchanges exceed either limit. Operator extracts short, speaker-labeled passages from accepted turns and rolls them into a summary. For example, a delivery date from an earlier exchange can follow the conversation into a later cloud or local response. Compaction adds no model call. The summary holds up to 2,048 bytes and uses at most one third of the space left after your question and note. With very little space it is omitted for that request. Type `/context` to see the actual summary sent. Use `history_turns: 0` to exclude both past exchanges and their summary from prompts.

Older accepted turns remain searchable with `/recall TEXT` inside their named session. Recall displays up to five matching exchanges with 500-character excerpts per message. Summaries are lossy. Use `/note` for details that should always be included. Starting another session switches context immediately. A temporary conversation lasts until switching sessions or exiting.

### Memory search in named chats

In a named chat, ask a question such as *“Why did we reschedule the release?”* By default, once the session has an accepted turn, Operator offers the model the read-only `search_memory` tool. A model can answer directly or request a search. The default keyword retriever returns up to three matching turns from that session. The answer and any cloud escalation receive the matching excerpts within the configured context budget. Set `history_turns: 0` to disable automatic memory search as well as past context. You can still search manually with `/recall TEXT`.

The **Execution** section shows the tool decision, matched turn IDs, retrieval time and the model call that requested it. The answer header identifies the model that delivered the reply. Tool arguments and retrieved text stay out of inference metadata.

### Enable hybrid memory search

Set these fields in `operator.yaml` to combine keyword matches with locally generated embeddings for the model’s `search_memory` tool.

```yaml
memory:
  search: hybrid
  embedding_model: nomic-embed-text
```

With Aspire, restart the AppHost to provision the embedding model. For standalone use, run `ollama pull nomic-embed-text` on the Ollama server configured under `local.endpoint`. The first lookup indexes existing accepted turns in that named chat. Subsequent lookups reuse the SQLite vectors and index newly saved turns. If the embedding provider is unavailable, chat uses keyword results and writes a warning when file logging is enabled. Manual `/recall TEXT` always performs a literal search.

### Search before answering

Set `memory.timing: before_invoke` in `operator.yaml` to search the active named chat once using your original question. The CLI shows **searched before answering**, lookup time and the IDs supplied to the model. A local draft, its judge and any cloud fallback share that evidence. A lookup can also bring saved excerpts into a standalone question, including when cloud mode or escalation sends that question to a cloud provider.

```yaml
memory:
  timing: before_invoke
  search: hybrid
  embedding_model: nomic-embed-text
```

Timing and ranking are independent. Use `search: keyword` to try this without an embedding model, or `timing: on_demand` to let the model decide when and what to search. Both timings require a named chat with recent history. Start one with `/session NAME`. [Live CLI comparison](docs/benchmarks/memory-timing.md)

### Benchmarking memory recall

Run `go run ./cmd/operator benchmark-memory` with Ollama available, or pass `-config <path>` to select a model and endpoint. The command runs nine questions twice each, alternating which version goes first. Both runs use the same recent messages, rolling summary and configured evaluators. Only one run in each pair offers `search_memory`. Source facts, superseded decisions and distractors reside in an isolated SQLite session, outside the visible model context.

For each question the report prints the generated search terms, retrieved turn IDs, lookup time, both answers, and the end-to-end latency difference. **Source hits@3** counts answerable recall questions whose expected turn reached the model in the three available result slots. **Supported citations** counts answers that cited that retrieved ID in the requested `[turn N]` format. Answer checks score the response text independently using fixture-specific patterns. Correction cases ask for only the latest value. Missing-fact cases expect `UNKNOWN`, including when a related turn was retrieved.

Three consecutive local runs of JetBrains Mellum2.1-12B-A2.5B-Instruct Q4_K_M with the validation evaluator produced the same quality scores. The table pools three passes over the same nine synthetic questions.

| Measure | Result |
| --- | ---: |
| Correct tool choice | 27/27 |
| Expected source turn retrieved / correctly cited | 12/18 each |
| Answer checks passed, baseline / tool enabled | 9/27 / 21/27 |
| Latest decision used | 6/6 |
| Missing fact answered with `UNKNOWN` | 6/6 |
| Paraphrased questions that retrieved the source | 0/6 |
| Mean added end-to-end latency across all questions | 0.77 s |

Mellum found the supplier’s missed shipment for “Why did we postpone the launch?” For “Why did we push back the release?” it searched for `release` and retrieved the codename instead. Likewise, `duplicate front door` missed the saved phrase “spare key.” The paired search benchmark replays these same tool arguments against both retrievers.

Run `go run ./cmd/operator benchmark-memory -compare-search` with the embedding model installed. The report compares the same eight memory questions and 32 saved turns, alternates method order, and shows the query, turn IDs, lookup time, and local answer for each pair. It times initial indexing separately. The standalone arithmetic control has no memory lookup and is excluded.

Two local passes with Mellum 2.1 Instruct Q4_K_M, validation-only evaluation and `nomic-embed-text` produced the same counts on each pass.

| Per pass on the same eight questions | Keyword | Hybrid |
| --- | ---: | ---: |
| Correct turn in the top three | 4/6 | 5/6 |
| Correct turn on paraphrases | 0/2 | 1/2 |
| Supported citations | 4/6 | 5/6 |
| Missing facts answered with `UNKNOWN` | 2/2 | 2/2 |
| Answers passing the fixture checks | 6/8 | 7/8 |
| Mean lookup time per pass, after indexing | <1 ms | 9–13 ms |

Hybrid search recovered the supplier explanation for `release`. For `duplicate front door` it retrieved an unrelated inventory turn, and Mellum answered `UNKNOWN`. A separate named-chat CLI run let Mellum choose its own tool query on a 26-turn fixture. It invoked hybrid search, retrieved only the codename turn, and answered `UNKNOWN` to the launch question. A gain on a replayed query does not guarantee recall in live chat. Building the 32-turn comparison index took 891 ms on the first pass and 308 ms on the second. Keyword search remains the default. [Retrieval and cache design](docs/architecture.md#hybrid-memory-retrieval)

## Commands

| Command | Effect |
| --- | --- |
| `/help` | Show available commands. |
| `/stats` | Show session usage, escalations, failures, latency and estimated cost. |
| `/models [auto]` | List modes and models with active and default labels, or select Auto. |
| `/local [MODEL]`, `/cloud [MODEL]` | Select local-only or cloud-only inference, optionally choosing a model by ID. |
| `/auto` | Use local-first routing with the two currently selected models. |
| `/threshold [value]` | Inspect or change the session threshold in the range 0–1. |
| `/session [NAME]`, `/sessions` | Create or reopen a named conversation, inspect the current session or list saved names. |
| `/session -` | Start a fresh temporary conversation. |
| `/note [TEXT]`, `/note -` | View, replace or clear the session's pinned user note. |
| `/context`, `/recall TEXT` | Inspect memory usage or search the active named session's saved turns locally. |
| `/history` | Show the active conversation and the last 20 persisted request records. |
| `/clear` | Clear the active conversation, rolling summary, pinned note and terminal view. In a named session this also clears its saved exchanges. |
| `/debug` | Toggle per-signal values, weights and detailed request metadata. |
| `/exit` | End the session and print the summary. |

Ctrl+C cancels an active request. At the prompt it exits. Mode and threshold changes last for the session. The first two lines of each reply identify the provider and model that supplied the final answer and the total time you waited for inference and routing. Below the answer, **Routing** gives the decision and its reason. **Execution** breaks out the time spent on the local draft, evaluation and any cloud call, with available token counts and estimated cloud cost. For Ollama, tokens per second uses reported generation time when available. End-to-end throughput uses output tokens divided by measured call duration and is labeled separately.

## Benchmark the cascade

With the AppHost running, start the on-demand benchmark and read its report.

```sh
aspire resource benchmark start
aspire logs benchmark --follow
```

The Aspire resource uses `examples/routing.jsonl`. To run a different dataset directly, set `OPERATOR_OLLAMA_ENDPOINT` to the Ollama URL shown by `aspire describe`, then run `go run ./cmd/operator benchmark -dataset path/to/rows.jsonl`.

For a resumable run, supply a checkpoint directory. Run the same command again to continue after the last recorded row.

```sh
go run ./cmd/operator benchmark -dataset examples/routing.jsonl -checkpoint-dir .aspire/bench-checkpoints
```

Operator saves aggregate results after each completed row, including rows with provider failures. On resume, look for `Restored N/M completed rows.` An interrupted in-flight row can run again. Changing the dataset or resolved configuration starts a separate report. Use a fresh directory to repeat the same experiment from scratch. [How benchmark checkpoints work](docs/architecture.md#benchmark-checkpoints)

The benchmark uses the configured **live providers** in automatic mode and can incur cloud charges. Each JSON line is an independent turn with a `prompt` and a boolean `expected_escalation`. A positive label means the reviewer wants cloud escalation. The [five example rows](examples/routing.jsonl) illustrate the format. For meaningful results, review drafts from your chosen local model, label a representative held-out dataset, and compare thresholds on the same rows.

| Metric | Definition |
| --- | --- |
| Precision | Expected escalations among the requests actually escalated. |
| Recall | Actual escalations among requests labeled for escalation. |
| Local acceptance | Requests answered locally divided by all requests. |
| Average latency | Mean elapsed time for local inference, evaluation, routing and any cloud call. Startup preload is excluded. |
| Estimated cost | Sum of priced cloud calls. Calls with missing usage or pricing are counted separately. |

In the dashboard, select **benchmark → Console logs** to follow each prompt as it completes. Each entry shows the expected and actual route, the reason, the model that answered and the total elapsed time. The final summary counts expected escalations caught, missed escalations, extra escalations, expected local accepts, local provider failures and unanswered requests. A cloud failure still counts as an escalation decision. An undefined ratio displays as `n/a`. Provider failures produce a nonzero exit status so an outage is visible in automated runs.

The end-to-end terminal benchmark drives the actual chat CLI and grades its discarded drafts and delivered answers. On an M3 Pro, the median Enter-to-answer wait was 5.58 s with Docker Llama and 2.13 s with native Llama across ten turns per backend. [Terminal benchmark, reproduction steps and per-turn results](docs/benchmarks/terminal-latency.md)

## Verify

```sh
aspire restore
gofmt -l cmd config internal aspire-apphost/apphost.go
go vet ./...
go build ./...
go test ./...
go -C aspire-apphost test ./...
```

The tests use scripted providers, loopback HTTP servers and temporary SQLite databases. They exercise the actual SDK adapter, routing policy, benchmark, conversation transitions and failure handling without model credentials.

### Try MAF session memory and structured output

In ordinary chat, Operator stores accepted turns in a MAF session and applies MAF’s sliding window at `history_turns`. Use `/context` to inspect retained turns and the rolling summary. The local self-evaluator uses MAF structured output for its verdict when the `self` strategy is enabled.

With Ollama listening on port 11434, run this experiment with any installed model that supports structured output. Replace `llama3.2:3b` with its model name.

```sh
go test -v -count=1 ./examples/maf -args -maf-model llama3.2:3b
```

The first message gives the model a random parcel code. The second asks for the code again using the same MAF in-memory session. On each turn MAF requests a JSON object, decodes it into a Go struct, and the test checks the exact code and prints the elapsed time. The experiment calls local Ollama directly through MAF’s OpenAI-compatible adapter. [Test source](examples/maf/session_test.go)
