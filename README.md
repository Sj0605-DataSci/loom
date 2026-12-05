# loom

loom is a research factory: agents that run research loops and pass through gates, so the work improves
without anyone watching each step.

The term borrows from 2026's *software factories* (StrongDM, OpenAI's harness engineering, Addy Osmani). A software
factory feeds a queue of intent through many agent loops and gates their output into production; engineers design
the environment and the feedback loops, not the code. loom applies the same idea to research:

| Software factory | loom |
|---|---|
| Agent loop | FreeHand's design in Go: a ~250-word prompt, one `bash` tool, a transcript the model edits, a meter |
| Knowledge | NoteWeave's prompts as skills (ideation, experiments, writeup, review, paper analysis) and its tools as `loom tool` commands |
| Infrastructure | any model (Claude, GPT, Ollama, vLLM, llama.cpp, Hugging Face, OpenRouter); Modal containers with GPUs; the filesystem the model chooses (`loom tool fs`: FUSE, mcpfs, S3) |
| Gates | `loom eval`: suites of tasks with check scripts |
| Feedback loop | `loom improve`: proposes prompt changes, keeps one only if a fail-closed gate says it scores better, and records every round in a ledger; `loom tool traces` + Unsloth fine-tune open models on the factory's own runs |
| Observability | `journal.jsonl` and `manifest.json` per session; OpenTelemetry spans to any OTLP backend |

Still missing for a full factory: a queue of research questions and the schedules that start runs from it
("accelerators").

## Demo

A small local model (qwen3 14B via ollama on a remote GPU box, reached through `ssh -L 11435:localhost:11434`):

```sh
loom -p "What OS and CPU is this machine?" --model ollama/qwen3:14b-q4_K_M --api-base http://localhost:11435/v1
loom --model ollama/qwen3:14b-q4_K_M --api-base http://localhost:11435/v1   # full-screen TUI
```

![headless](demo/headless.png)
![TUI](demo/tui.png)

## Use

```bash
make build                       # bin/loom; `make linux` adds the binary `loom modal` uploads
export ANTHROPIC_API_KEY=...

bin/loom                                         # interactive, in the current directory
bin/loom -p "survey test-time training and propose 3 experiments"
bin/loom -c                                      # continue the last session here
bin/loom --model gpt-6.2-astra                   # OpenAI Responses API
bin/loom --model ollama/qwen3:32b                # local, through Ollama
bin/loom --model hf/Qwen/Qwen3-Coder-480B-A35B-Instruct   # Hugging Face Inference Providers (HF_TOKEN)
bin/loom --model vllm/my-unsloth-tune            # a vLLM server on :8000
bin/loom tool --help                             # papers, pdf, datasets, fs, traces

bin/loom eval evals/ -j 4 -n 3                   # each task 3 times, 4 at once
bin/loom improve evals/ --rounds 5               # stops at the first promotion for your approval; --auto keeps going
bin/loom modal --gpu L4 --pip torch,unsloth -- "fine-tune on sft.jsonl with the finetune-unsloth skill"
```

### Models

The model name selects the provider: `claude-*` uses Anthropic, `gpt-*`/`o<N>` uses OpenAI, and a `PRESET/` prefix
names any other. Presets are `anthropic`, `openai` (Responses), `openai-chat`, `ollama`, `vllm`, `llamacpp`, `hf`
and `openrouter`. `--api-base` points any preset elsewhere.

On Claude, loom uses adaptive thinking at effort `high` (Opus 5.5 defaults to `medium`), streaming, prompt caching
and server-side refusal fallbacks. Thinking blocks and OpenAI reasoning items stay in the transcript and go back
unchanged.

One caution about transcript editing: models with preserved thinking check that earlier history wasn't changed. If
the API rejects an edited transcript, loom restores the last accepted one and tells the model.

### Evals

An eval suite is a directory with one folder per task:
- `task.md`: what the agent is asked
- `check.sh`: exits 0 when `$LOOM_EVAL_WORKDIR` holds the right result
- optional `setup.sh`, `files/`, and `task.json` (`{"protected": true, "timeout_s": 1800, "max_cost_usd": 2}`)

`loom improve` never promotes a candidate that makes a protected task worse, and a tie keeps the current prompt.

### Tracing

Set `OTEL_EXPORTER_OTLP_ENDPOINT` (and `OTEL_EXPORTER_OTLP_HEADERS` if the backend needs auth). Each run becomes
one trace: an `agent.run` span, plus a `chat` span per model call and an `execute_tool` span per command, with
GenAI semantic-convention attributes. This works with Langfuse, Logfire, Jaeger, Tempo and Honeycomb.

### Optional keys

- `S2_API_KEY`: Semantic Scholar. Without it, requests share a rate-limited public pool.
- `TAVILY_API_KEY`: Kaggle results in dataset search.
- `HF_TOKEN`: Hugging Face models.
- `OPENROUTER_API_KEY`: OpenRouter models.

## Layout

```
cmd/loom/            CLI: flags, the REPL, terminal display, eval / improve / modal commands
internal/agent/      the loop: Agent, Tool/Toolset, Bash, Store, Meter, Journal, events
internal/provider/   model APIs: Anthropic, Chat Completions, Responses; streaming; presets
internal/tools/      `loom tool` commands
internal/workspace/  ~/.loom: sessions, skills, the context block
internal/eval/       suites, checks, scores
internal/rsi/        fail-closed gate, ledger, improvement loop
internal/trace/      OTLP/JSON exporter
internal/modal/      Modal app generator and runner
assets/              system prompt and skills (NoteWeave prompts, LaTeX templates, Unsloth fine-tuning)
```

`make check` runs golangci-lint (`.golangci.yml`) and the tests with the race detector. The harness uses only the
Go standard library. It calls model APIs over plain HTTP rather than through their SDKs, so a single transcript
format moves between providers.

FreeHand (MIT, `LICENSE.freehand`) supplied the design and the prompt. NoteWeave supplied the research prompts and
tools.
