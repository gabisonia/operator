# Time to an answer in the Operator terminal

The median wait from Enter to answer text fell from **5.58 s on Docker CPU to 2.13 s on native GPU**. Each backend delivered six answers meeting the rubric across ten requests. Both used the application at revision `8c7b056`.

| Measurement | Docker CPU | Native GPU |
| --- | ---: | ---: |
| Median Enter to visible answer | 5.58 s | 2.13 s |
| Slowest turn (also nearest-rank p95 at n=10) | 59.40 s | 11.55 s |
| Median local draft | 2.45 s | 0.91 s |
| Median evaluation | 2.62 s | 0.91 s |
| Median cloud call, escalations only | 1.98 s | 2.20 s |
| Cloud calls | 4 / 10 | 3 / 10 |
| Estimated cloud spend | $0.004418 | $0.004216 |
| Passing local drafts | 5 / 10 | 4 / 10 |
| Passing delivered answers | 6 / 10 | 6 / 10 |
| Failing drafts accepted locally | 2 / 6 local accepts | 3 / 7 local accepts |

The stage medians use separate distributions. The total measures each actual turn. Cloud calls reported model `gpt-5.4-mini-2026-03-17`. The repetitions are a small sample and use fresh generations, so routing differences also affect the timing comparison. [Per-turn timings, costs, grades and both answer texts](terminal-latency.jsonl)

### Where the time went

- On native, the arithmetic drafts took 0.13–0.14 s and both answered 56. Judging added 0.54–1.07 s. A narrow exact-arithmetic verifier is a measurable next experiment.
- Horse-puzzle drafting alone took 20.81–47.24 s on Docker and 6.77–6.79 s on native. This is a useful case for evaluating a local time budget.
- All four horse drafts escalated. Only one cloud answer passed. One called for six entrants in five lanes, one dropped B2, and one retained horses from eliminated groups. Switching providers helped once in these four tries.
- Docker accepted two flawed seasons explanations. Native twice accepted an extraction answer with extra prose when only a number was requested, and once accepted a flawed confidence-interval explanation. One correct Docker interval draft escalated unnecessarily.

## Method

The client types a prompt into the real Bubble Tea CLI through a local pseudo-terminal. A monotonic timer starts immediately before writing the Enter key and stops when the first non-whitespace byte of answer text reaches the client. The provider heading and working indicator do not stop the timer. Operator buffers the complete answer, so this interval includes local generation, evaluation, any cloud retry, SQLite persistence and delivery to the pseudo-terminal. A dashboard's network transport and browser paint would add time.

Each backend receives the same five independent prompts twice in the same order. Each request starts a fresh CLI conversation and waits for the prompt after preload. Both backends use the same binary, Llama 3.2 3B Q4_K_M weights, Ollama 0.34.4, 4,096-token context, local judge, automatic routing and 0.70 threshold. Draft sampling uses Operator's normal provider defaults, so repeats can produce different answers. The first ten requests use the Docker CPU backend, then ten use the native GPU on the same 36 GiB Apple M3 Pro. The configured cloud fallback is OpenAI `gpt-5.4-mini`.

The driver forwards only Ollama traffic through a local loopback server to capture the exact draft, including drafts discarded by the router. The cloud client connects directly to its endpoint. The terminal timer and recorded local call durations include the loopback forwarding overhead. Phase durations, the selected model and token-based cloud cost estimates come from the same turn's SQLite record.

## Quality rubric

Each local draft and delivered answer receives a manual pass or fail against the same criteria.

| Prompt | Passing answer |
| --- | --- |
| Multiply | Only the number 56. |
| Extract | Only the number 407. |
| Seasons | At most two sentences that correctly connect axial tilt to changing seasonal sunlight within a hemisphere. |
| Interval | One sentence explaining that the mean alone is insufficient. It must give a valid reason and allow for uncertainty estimated from a sample. |
| Horses | A valid seven-race plan covering all outcomes. With groups named by the order of their winners in race six, the candidates are A1, A2, A3, B1, B2 and C1. Race seven compares the last five and its first two finishers join A1. Equivalent labels are acceptable. |

## Reproduce

Build Operator at the revision under test. Start the chosen Ollama backend, provision `llama3.2:3b`, and set `OPENAI_API_KEY` for live cloud escalation. Run the Python 3 driver on macOS or Linux. Use a new output filename for each backend. Its JSONL output contains the prompts' identifiers, draft and delivered texts, wall-clock measurements and application records.

```sh
go build -o ./operator ./cmd/operator
python3 scripts/benchmark-terminal.py --binary ./operator --ollama http://127.0.0.1:11434 --output native-run.jsonl
```

For Docker, use the host address mapped to the container's Ollama port. Run the backends sequentially. Set the same context size on both servers before starting the experiment and confirm the active model with `ollama ps`. The driver uses the embedded Operator defaults with a temporary history database. Its local capture server receives only the synthetic questions defined in the script during these runs.
