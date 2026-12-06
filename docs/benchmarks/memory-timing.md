# Search before answering or on demand

On the local Mellum fixture, searching before generation supplied the correct turn in all eight recall trials. Mellum gave the right answer with a supporting citation in three of them. On-demand search supplied the correct turn six times, but none of those replies passed both the answer and citation checks.

| Measured across two passes | On demand | Before answering |
| --- | ---: | ---: |
| Recall questions with expected turn in the top three | 6/8 | 8/8 |
| Correct recall answer with supporting turn citation | 0/8 | 3/8 |
| Missing facts answered with UNKNOWN | 4/4 | 4/4 |
| Standalone questions answered correctly | 4/4 | 4/4 |
| Standalone questions with saved excerpts in the prompt | 1/4 | 4/4 |
| Mean Enter-to-visible-answer time, all questions | 1.761 s | 0.834 s |
| Mean time for recall questions | 2.012 s | 1.004 s |
| Mean time for standalone questions | 1.171 s | 0.487 s |

For “What held up our rollout?”, the before-answer lookup included the supplier’s missed shipment. Mellum still replied UNKNOWN on the first pass. For “Whose job is checking the lantern now?”, the same mode supplied both the original assignment and its correction. Mellum named Rowan Pike and cited turn 5 on both passes. A reply containing only `[turn 5]` earns retrieval credit if turn 5 was supplied, but earns no answer credit.

## Method

The harness sends real keystrokes to a local-only Operator CLI. Four recall questions, two missing facts and two standalone controls each run twice per mode, for 32 measured turns. Each turn starts a fresh CLI process on a copy of the same SQLite fixture with five source turns, 24 distractors and a warmed embedding cache. One recent exchange and a filler-only summary are visible before lookup. The harness alternates which mode goes first and reverses that order on pass two.

Both modes use Mellum 2.1 Instruct Q4_K_M, hybrid keyword and Nomic embedding retrieval, and validation-only evaluation. Latency starts at Enter and ends when the buffered answer first appears. It excludes process startup, model preload and indexing. Results describe these eight prompts on a warm local server. On-demand remains the default. Before-answer retrieval can inject irrelevant history even when the answer remains correct.

## Reproduce

With both models installed on the local Ollama server, run from the repository root on macOS or Linux with Python 3.

```sh
go build -o operator ./cmd/operator
python3 scripts/benchmark-memory-timing.py --binary ./operator --model hf.co/JetBrains/Mellum2.1-12B-A2.5B-Instruct-GGUF:Q4_K_M
```

The harness prints the returned turn IDs, delivered answer, lookup status and elapsed time for each question, followed by the scores. It uses a temporary database and rejects a run with a failed lookup or a logged fallback to keyword search. [Fixture, prompts and scoring](../../scripts/benchmark-memory-timing.py)
