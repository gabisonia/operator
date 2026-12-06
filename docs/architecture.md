# Architecture under test

Operator implements a **local-first hybrid inference cascade**. The first stage is a resident local model, the second is a cloud model, and an application-level quality gate decides whether to use the second stage. A successful local turn saves a cloud call. An escalated turn pays the latency of the local draft and its evaluation before cloud inference begins. Manual modes let an operator exercise each path independently.

## Local runtime

The Go AppHost defines the runtime graph. The `local.hosting` setting selects a Docker container with a named model volume or a native Ollama process with a host model directory. The model resource provisions the name read from Operator’s YAML. Both Go resources wait for that model and receive the allocated Ollama endpoint. The AppHost registers the OpenAI-compatible endpoint as an external service. Both Go resources receive its base URL, and cloud access is optional. The chat and benchmark start on request. The chat runs in a pseudo-terminal accessible from the Aspire dashboard. SQLite runs inside the CLI process and stores its database on the host.

```mermaid
flowchart LR
    Host[Go AppHost] --> Ollama[Docker or native Ollama]
    Ollama --- Volume[(Model weights)]
    Ollama --> Model[Configured model ready]
    Ollama -->|Hybrid search enabled| Embeddings[Memory embedding model]
    Embeddings --> Chat
    Model --> Chat[Go chat terminal]
    Model --> Bench[On-demand Go benchmark]
    Chat -->|Escalation| Cloud[External cloud API]
    Bench -->|Escalation| Cloud
    Chat --> Dashboard[Aspire dashboard traces]
    Bench --> Dashboard
```

## Request lifecycle

```mermaid
flowchart TD
    Q[Question, pinned note, recent turns and rolling summary] --> M{Mode}
    M -->|Auto or local| L[Generate buffered Ollama draft]
    M -->|Cloud only| C[Cloud Chat Completions]
    L -->|Success| V[Validate text and finish reason]
    V -->|Pass| E[Evaluate available signals]
    E --> S[Compute composite score]
    S --> R{Route by mode and threshold}
    V -->|Fail| F{Auto mode?}
    L -->|Provider error| F
    F -->|Yes| C
    F -->|No| X[Return failure]
    R -->|Accept or local only| A[Deliver local answer]
    R -->|Escalate| C
    C -->|Success| B[Deliver cloud answer]
    C -->|Error| X
    A --> H[Commit accepted turn]
    B --> H
    H --> T[Update session summary]
    X --> T
```

The UI submits one request at a time. The engine returns one final result; the completion action records its metadata in SQLite and the UI commits a successful answer to its bounded conversation. A write error is visible alongside the result. Cancellation propagates through HTTP requests and prevents a canceled local call from starting a cloud fallback. Failed turns, the self-evaluation prompt and rejected drafts stay outside the conversation.

Model selection lives in the running CLI. When `/local MODEL` succeeds, the UI adopts a prepared engine containing the new Ollama generator and matching evaluator. The load uses the configured keep-alive and timeout. `/cloud MODEL` replaces the cloud adapter and updates the model ID used for pricing. Both paths reuse conversation state, memory tools, the routing threshold and accumulated statistics. `/auto` routes between the selected pair.

## Conversation context

Operator assembles one provider-neutral transcript before routing. This keeps an accepted cloud answer available when the next turn returns to Ollama. A provider-neutral MAF session holds the accepted user and assistant messages. Operator commits the selected answer to that session after routing, then passes its bounded transcript to each inference run. This keeps draft generation and judge calls out of shared memory. [Agent Framework Go session source](https://github.com/microsoft/agent-framework-go/blob/v0.3.1/agent/session.go)

A named session stores its note and accepted exchanges in SQLite. A transaction reads the recent window and updates a rolling summary through the last older turn’s version. Existing transcripts are summarized on first use. Later requests reuse the checkpoint and process newly displaced turns. Increasing the history window rebuilds the relevant prefix from the original transcript. Version checks on user writes protect concurrent edits and clears. For active chats, MAF’s sliding-window strategy selects the complete exchanges to retain at the configured turn limit. Operator adds displaced exchanges to its rolling excerpt summary. Temporary sessions keep that summary in memory.

Prompt assembly also compacts whole exchanges that exceed the current request’s byte budget. This extra compaction applies only to that request, so a shorter follow-up can use those turns verbatim. The summary takes up to one third of the space left after the question and pinned note. Each excerpt retains its source speaker. For long messages, selection favors sentences that share terms with the other side of the exchange and contain numeric details. Older excerpts expire as the summary fills. Local and cloud inference receive the same prompt. Named sessions keep the full transcript for local search.

### Memory retrieval timing

The UI binds the original question, active session and current turn version before submitting a turn. Temporary chats and chats with no visible history skip retrieval. The `memory.timing` setting controls when the engine searches, independently of keyword or hybrid ranking.

```mermaid
flowchart TD
    Q[Eligible named chat] --> T{Retrieval timing}
    T -->|on_demand| M[Model chooses whether to call search_memory]
    M -->|Tool call| R[Search using model keywords]
    M -->|Answer| E[Evaluate or deliver answer]
    T -->|before_invoke| B[MAF text search with original question]
    R --> P[Attach bounded quoted evidence]
    B --> P
    P --> A[Generate answer and reuse context on escalation]
    A --> E
```

With `before_invoke`, the engine invokes the MAF text-search context provider once at the routing boundary, before the first model call. Only the current raw question goes into the SDK hook. Pinned notes, summaries and prompt formatting remain outside the search query. The lexical scorer uses the first 16 terms and hybrid search embeds the full question. The provider returns source excerpts as context. Operator folds them into the same byte-bounded prompt used for on-demand lookup. An empty result leaves the prompt intact. Lookup errors appear in execution metrics and the model can still answer from the original context. Cancellation stops the turn. [MAF text-search provider](https://github.com/microsoft/agent-framework-go/blob/v0.3.1/agent/textsearch/provider.go)

### On-demand memory tool execution

For a named session with recent history, Operator exposes a schema-only declaration of the Agent Framework function `search_memory` to the model. Native Ollama and OpenAI-compatible tool calls take the same path. The orchestrator validates the arguments with the framework, binds the session name and upper turn version, and runs a parameterized SQLite query. A turn ID is the stored exchange version within its session. Keyword matches are ranked by distinct terms matched and then recency.

After a lookup, Operator labels the excerpts as quoted evidence and issues an answer call with tools disabled. The evaluator and any cloud fallback receive that same evidence. The byte budget prioritizes the assembled current message, followed by retrieved excerpts and recent whole exchanges. An empty result tells the model the query found no matching turn. Inference metadata includes tool status, turn IDs, elapsed time and measured model usage. Cloud estimates include both cloud calls when the cloud model requests the search. Temporary chats follow the ordinary model path.

### Hybrid memory retrieval

The default `memory.search: keyword` path uses SQLite alone. With `hybrid`, MAF’s `openaiprovider.NewEmbeddingGenerator` sends batches to the configured Ollama server’s `/v1/embeddings` endpoint. The Nomic model receives separate query and document prefixes. The tool keeps the same arguments, session scope, and upper turn version. [MAF embedding adapter](https://github.com/microsoft/agent-framework-go/blob/v0.3.1/provider/openaiprovider/embedding.go)

```mermaid
flowchart LR
    Tool[Bound search_memory request] --> K[SQLite keyword ranking]
    Tool --> V[Hybrid mode]
    V -->|Query and uncached turns| M[MAF embedding generator on Ollama]
    M --> C[(SQLite turn vectors)]
    C --> S[Cosine ranking within session and version]
    K --> F[Interleave ranks and keep three distinct turns]
    S --> F
    F --> A[Bounded evidence for the answer]
```

On the first hybrid lookup, Operator indexes the first 512 characters of each speaker’s message in batches of up to 16 accepted turns. It caches float32 vectors by session, turn version, embedding endpoint, model name and input-format version. Embedding calls run outside SQLite transactions. A cache write verifies that the source turn still exists. Clearing a session deletes its vectors in the same transaction as its transcript.

Operator scans the scoped vectors and keeps the three highest cosine scores at or above 0.5, breaking ties by recency. It alternates keyword and semantic ranks, starting with the strongest literal hit, and returns up to three unique turns. Semantic-only hits expose the first 260 characters per speaker. The similarity cutoff is an experimental retrieval setting. Chat falls back to lexical retrieval on embedding failure. The paired benchmark propagates that failure so the hybrid measurements always include a working embedding provider.

## Components

```mermaid
flowchart LR
    UI[Bubble Tea and Lip Gloss] -->|Commit accepted turn| H[MAF session memory]
    H --> W[MAF sliding window and Operator rolling summary]
    W -->|Bounded conversation| E
    UI --> E[Inference engine]
    BM[JSONL benchmark] --> E
    BM <-->|Restore or save aggregate report| CP[(Optional MAF filesystem checkpoints)]
    E --> P[Provider interface]
    E --> EV[Evaluation pipeline]
    EV -->|Structured local review| P
    EV --> SC[Composite scorer]
    E --> RT[Routing policy]
    P --> AF[Microsoft Agent Framework]
    AF --> O[Ollama native adapter]
    AF --> C[OpenAI Chat Completions adapter]
    UI --> DB[(SQLite records and named sessions)]
    E --> OT[OpenTelemetry spans]
```

| Package | Responsibility |
| --- | --- |
| `cmd/operator` | Loads YAML, composes providers and evaluator, preloads Ollama, starts chat or benchmark. |
| `internal/chat` | Shared provider contract, optional token evidence, and prompt assembly from the current request, pinned note and recent complete turns. |
| `internal/provider` | Maps conversation messages into framework messages, collects responses and extracts only reported metrics. |
| `internal/evaluation` | Runs independent strategies and injects the scoring function. A trained classifier can replace `Pipeline.Score` using the same signals and missingness information. |
| `internal/routing` | Pure decision function of mode, threshold, evaluation and local error. |
| `internal/inference` | Executes each phase, measures duration and accounts for usage and estimated cost. |
| `internal/persistence` | Stores inference metadata and manages named session transcripts, pinned notes and transcript search in SQLite. |
| `internal/ui`, `internal/benchmark` | Interactive and labeled-dataset entry points into the same engine. |
| `config`, `internal/telemetry` | Validated YAML defaults, structured logging and optional file-exported OpenTelemetry traces. |

## Agent Framework integration

The implementation pins Microsoft Agent Framework for Go v0.3.1. For Ollama, `agent.New` wraps a native HTTP provider via `agent.ProviderConfig.Run`. That provider yields an `agent.ResponseUpdate` containing the text and native response. The cloud adapter uses `openaiprovider.NewChatCompletionsAgent` with the configured base URL. Both paths invoke `Agent.Run` with `agent.Stream(false)` and collect the response with `Collect()`. Operator owns the accepted transcript so it can make the commit decision after routing. [Agent implementation](https://github.com/microsoft/agent-framework-go/blob/v0.3.1/agent/agent.go) · [Response stream](https://github.com/microsoft/agent-framework-go/blob/v0.3.1/agent/response.go) · [Chat Completions adapter](https://github.com/microsoft/agent-framework-go/blob/v0.3.1/provider/openaiprovider/chat.go)

Startup uses Ollama’s empty `/api/generate` request. Native `/api/chat` exposes keep-alive, completion status, token counts, evaluation time and optional output-token log probabilities. When enabled strategies need them, the adapter asks for five alternatives per generated position. It retries once without that option if Ollama explicitly rejects log probabilities. Both attempts share a deadline. [Ollama chat contract](https://docs.ollama.com/api/chat) · [Ollama residency](https://docs.ollama.com/faq)

## Evaluation and routing

| Signal | Implementation and interpretation |
| --- | --- |
| Validation | Empty text or an explicit finish reason other than `stop` vetoes the draft. For prose procedures with multiple numbered step headings, a reference such as “from Step 4” triggers review if the draft never defines that step. A short answer can pass. Validation has zero numerical weight by default. |
| Log probability | Exponentiate the mean natural log probability of the emitted tokens. A high value indicates the model readily predicted those tokens. |
| Entropy | At each position, use the reported top-k probabilities and one bucket containing their remaining mass. Compute Shannon entropy divided by `ln(k+1)`. The score is one minus the mean normalized entropy. Grouping the tail loses information about uncertainty within that tail. |
| Self-evaluation | A separate local call checks the candidate against the request and returns a concrete check, whether the conclusion follows from the evidence, a verdict and a routing score. The Ollama judge uses MAF structured output to request its JSON schema and decode a typed review, with temperature zero and a 192-token output limit. An unsubstantiated conclusion, an incorrect or uncertain verdict, an unavailable judge or an incomplete review sends automatic mode to the cloud. The same model can still endorse an erroneous answer. |
| Composite | Sum each available value times its weight and divide by the sum of available positive weights. The default positive weights are 0.25 for log probability, 0.15 for entropy and 0.60 for self-evaluation. |

Missing token evidence contributes neither a value nor a weight. An explicit review failure takes precedence over the composite score. For example, if both token strategies are unavailable, a valid self-evaluation of 0.65 yields a composite of 0.65. At the default 0.70 threshold that draft escalates. Equality accepts. Automatic mode also escalates when all weighted signals are unavailable, validation fails or the local provider errors. Local-only mode can return a valid draft below threshold, and it reports an error when local inference or validation fails. Cloud-only mode skips both local stages.

## Benchmark checkpoints

With `benchmark -checkpoint-dir DIR`, Operator hashes the ordered dataset rows and resolved configuration to identify the run in MAF’s filesystem checkpoint store. After each completed row, it saves the aggregate report, including counters, latency and cost. On resume, the saved request count identifies the next row. An interruption before a row’s checkpoint is written can cause that row’s inference to run again.

## Reading the measurements

All phase timings use the Go monotonic clock around the relevant work. Total latency covers the engine turn through its final decision and response, excluding preload, SQLite and terminal rendering. Ollama and cloud token counts are recorded per call, with local judge counts attributed to evaluation. Estimated cloud cost uses the configured model’s input and output rates and the provider’s token counts.

The session’s local and cloud percentages count delivered answers divided by submitted requests. Failures account for the remainder. Escalation rate divides automatic escalations by automatic requests, including unsuccessful cloud attempts. The benchmark uses the same routing engine and treats escalation as the positive class. To investigate the trade-off, vary the threshold and compare precision, recall, local acceptance, average latency and estimated cost. The labels define the desired route for the chosen workload; verifying the correctness of a final answer requires answer-level labels.
