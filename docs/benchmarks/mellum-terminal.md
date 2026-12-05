# JetBrains Mellum 2.1 Instruct in Operator

On a 36 GiB Apple M3 Pro, native Ollama 0.34.4 loaded the Q4_K_M weights and reported full GPU residency with a 4,096-token context. The model manifest digest starts with `ae9559075c7c`. Mellum served as both the local drafter and the schema-constrained judge in automatic mode at threshold 0.70. [Official JetBrains GGUF model card](https://huggingface.co/JetBrains/Mellum2.1-12B-A2.5B-Instruct-GGUF)

| Prompt | Delivered by | Local draft | Evaluation | Cloud call | Enter to answer |
| --- | --- | ---: | ---: | ---: | ---: |
| Multiply | Mellum | 0.33 s | 1.40 s | — | 1.75 s |
| Extract | Mellum | 0.30 s | 1.13 s | — | 1.45 s |
| Seasons | Mellum | 0.82 s | 1.03 s | — | 1.87 s |
| Confidence interval | Mellum | 0.58 s | 1.12 s | — | 1.72 s |
| Horse puzzle | OpenAI | 9.07 s | 2.25 s | 3.36 s | 14.70 s |
| Go deduplication | Mellum | 2.09 s | 1.42 s | — | 3.52 s |

The median wait for the five shared prompts was 1.75 s in this single pass. One cloud call cost an estimated $0.002430. All six turns completed. Local token log probabilities, the entropy signal and the structured self-review were available in this setup. The earlier native Llama result used two passes, so these medians alone cannot establish a model ranking. [Captured local and delivered answers](mellum-terminal.jsonl)

## What the answers showed

- Mellum returned exactly 56 and 407 on the two short tasks. It explained seasons using axial tilt and varying sunlight.
- It correctly declined to compute an interval from a mean alone. Its explanation cited missing population standard deviation and sample size, leaving out the option of estimating uncertainty from sample variability.
- The horse draft proposed seven entrants for five lanes. Mellum’s judge escalated. The cloud response supplied the correct six candidates and five final entrants, though its introduction prematurely ordered the heat winners before race six.
- Mellum returned the requested Go function locally. The code compiled and passed eight subtests, used a single pass with a map and allocated independent output storage. This is one checked function.

## Configuration and reproduction

Set the following fields in the root `operator.yaml` on a machine with native Ollama available. Restart Aspire so it provisions the model. Operator uses the selected local model for both answering and self-evaluation.

```yaml
local:
  hosting: native
  model: hf.co/JetBrains/Mellum2.1-12B-A2.5B-Instruct-GGUF:Q4_K_M
```

To repeat the terminal trial, build Operator and run the POSIX benchmark driver. Use the URL of the native Ollama resource from Aspire and make the cloud key available through `OPENAI_API_KEY` for automatic escalations.

```sh
go build -o ./operator ./cmd/operator
python3 scripts/benchmark-terminal.py --binary ./operator --ollama http://127.0.0.1:11434 \
  --model hf.co/JetBrains/Mellum2.1-12B-A2.5B-Instruct-GGUF:Q4_K_M \
  --passes 1 --include-go --output mellum-run.jsonl
```

The first five questions and grading rules come from the [terminal latency benchmark](terminal-latency.md). The sixth asks for a Go function that deduplicates integers in first-seen order, distinguishes nil from empty input, and returns independent storage in expected linear time. The prompt requests just the function. The Go check covers nil, empty, singleton, repeated, already distinct and mixed values, plus storage independence for populated and empty inputs.
