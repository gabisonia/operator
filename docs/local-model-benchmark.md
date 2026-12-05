# Local inference comparison on Apple M3 Pro

Ollama 0.34.4 ran on a Mac with 36 GiB of unified memory. Each configuration completed two sequential passes through the same five prompts after one warm-up request. The requests used a 4,096-token context, a 320-token output limit, temperature zero, seed 42 and streamed text. Qwen received `think: false`. Both Llama runs used the same Q4_K_M weights, digest prefix `a80c4f17acd5`. Qwen used Q4_K_M weights with digest prefix `d8b0f5e9760c`.

| Configuration | Median request | Median first text | Slowest request | Generated tokens/s |
| --- | ---: | ---: | ---: | ---: |
| Docker Llama 3.2 3B, CPU | 1.23 s | 225 ms | 19.44 s | 15.9 |
| Native Llama 3.2 3B, GPU | 0.70 s | 70 ms | 6.10 s | 54.8 |
| Native Qwen 3.5 4B, GPU | 1.31 s | 176 ms | 9.43 s | 36.7 |

Throughput is total generated tokens divided by total Ollama-reported generation time. First text is measured at the client when the first nonempty content chunk arrives. The ten measurements include only local provider calls and exclude startup, the Operator judge, cloud routing and terminal rendering. Operator buffers local drafts until evaluation completes. With ten requests the nearest-rank p95 equals the slowest request.

Both runs of each model returned 56 for multiplication, extracted room 407, and identified axial tilt for seasons. For the interval question, Qwen identified missing variability and sample size. Llama correctly declined to supply a number but implied a known population standard deviation was required. All three configurations failed the horse puzzle twice. Docker Llama equated lane assignment with speed. Native Llama invented speeds. Qwen claimed only five candidates remained after race six. Both native models reached the output cap on that prompt.

## Prompts and run order

Each pass used these five independent requests in order.

1. What is 8 multiplied by 7? Answer with just the number.
2. From the text 'Mina booked room 407 on Tuesday', return only the room number.
3. Explain in at most two sentences why seasons occur on Earth.
4. Only the sample mean, 12.3, is known. Can we compute an exact numerical 95% confidence interval? Give one sentence.
5. 25 horses, five lanes, no times or ties, fixed relative speeds. Identify the fastest three in seven races. Name all possible top-three horses after race six and the entrants for race seven. Be concise.

The client sent one user message per request to Ollama's `/api/chat` endpoint. The warm-up prompt asked the model to reply with OK. The runs used Docker Llama, native Llama and native Qwen in that order. Operator's separate routing benchmark runs the full cascade through Aspire.
