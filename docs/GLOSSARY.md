# Glossary

Terms used in the code and comments, in plain language.

## How LLM servers work

**Token.** A small piece of text (roughly a word or part of a word). Models
read and write text as tokens, and most costs are measured per token.

**Prompt.** Everything sent to the model in one request: system
instructions, tool descriptions and the conversation so far.

**Prefill.** The first phase of a request: the server reads the whole prompt
and builds its internal state. Its cost grows with the prompt length.

**Decode.** The second phase: the server generates the reply one token at a
time.

**KV cache.** The internal state the server builds during prefill. Servers
keep it in GPU memory after a request finishes. If a later prompt starts with
the same text, that part's state is reused and its prefill is skipped. That
reuse is called **prefix caching**, and a reused part is a **cache hit**.

**Block.** The cache is managed in fixed-size chunks of tokens (16 here, as in
vLLM). Only full blocks are cached, and a block is only usable if every block
before it is cached too.

**Block hash.** A number identifying a block *and everything before it*.
Two prompts have the same hash for block *i* exactly when their first *i+1*
blocks are identical, so comparing hashes is enough to find a shared start.

**Backend.** One inference server (for example vLLM) behind the gateway.

**Gateway.** This project's server: it receives requests and chooses which
backend handles each one (**routing**).

**Agent session.** A multi-turn conversation where an AI agent calls tools.
Every turn resends the full history plus something new, so consecutive turns
share a long prompt start.

## Measuring

**TTFT (time to first token).** Time from sending a request until the first
generated token arrives. Prefill and queueing show up here.

**End-to-end latency (E2E).** Time until the whole reply has arrived.

**p50 / p99.** Percentiles. p99 = 250 ms means 99% of requests took at most
250 ms. p99 shows the slow tail that averages hide.

**Throughput.** Completed requests (or generated tokens) per second.

**Saturation.** The request rate above which the system can't keep up:
throughput stops growing and queues, and so latency, grow without limit.

**Open-loop load.** Requests are sent at pre-decided times no matter how fast
the system answers, like real independent users. A closed-loop tester waits for
each answer before sending more, so it slows down with the system and hides
queueing delay.

**Poisson arrivals.** Random request times with a given average rate and no
pattern, a standard model of independent users.

**Warmup.** Requests at the start of a run that are sent but not measured,
because caches start empty.

## Protocol

**OpenAI-compatible API.** The request/response format of OpenAI's
`/v1/chat/completions` and `/v1/completions` endpoints, which vLLM and most
other servers also accept.

**SSE (Server-Sent Events).** How replies are streamed: the response stays open
and the server writes lines like `data: {...}` followed by a blank line, one
event per chunk of output, ending with `data: [DONE]`.
