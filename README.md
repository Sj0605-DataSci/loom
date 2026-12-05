# loom

A research harness: FreeHand's design, NoteWeave's research mission, in one Go binary.

- **FreeHand core**, ported from [microsoft/FreeHand](https://github.com/microsoft/FreeHand) (MIT; see
  `LICENSE.freehand`). A ~250-word descriptive prompt, one `bash` tool, a `transcript.json` the model edits to manage
  its own context, and a status line after every turn showing turn, context size, tokens, cost and time. There's no
  plan mode, todo tool, sub-agents or automatic compaction.
- **NoteWeave research**, from [noteweave-cli](https://github.com/Sj0605-DataSci/noteweave-cli):
  - Its prompts ship as skills: `research-ideation`, `experiments`, `paper-writeup` (with ICBINB and ICML LaTeX
    templates), `paper-review` (with few-shot reviews) and `paper-analysis`. The model sees one line per skill and
    reads the full file when a task calls for it.
  - Its tools are commands, not model tools: `loom tool papers search|bibtex`, `loom tool pdf`,
    `loom tool datasets`.
- **Filesystem choice is the model's.** `loom tool fs` reports the OS, `/dev/fuse`, macFUSE, and which of mcpfs,
  s3fs, mount-s3, rclone and modal are installed. A one-line summary goes in the first message, so the model can
  mount what fits or ask the person first.

## Use

```bash
go build -o bin/loom ./cmd/loom
export ANTHROPIC_API_KEY=...            # or OPENAI_API_KEY with --model gpt-...
bin/loom                                # interactive, in the current directory
bin/loom -p "survey recent work on test-time training and propose 3 experiments"
bin/loom -c                             # continue the last session here
bin/loom --model qwen3:32b --api-base http://localhost:11434/v1 --api-key-env ""   # Ollama
bin/loom tool --help
```

Optional keys:
- `S2_API_KEY`: Semantic Scholar. Without it, requests share a public pool that is often rate-limited.
- `TAVILY_API_KEY`: adds Kaggle and web results to dataset search.

`pdftotext` (poppler) extracts PDF text.

## Session layout

`~/.loom/sessions/<id>/` holds:
- `prompt.md`
- `config.json`
- `transcript.json`: the model's editable context
- `meta.json`: the meter
- `log/journal.jsonl`: every call, tool call, edit and usage event
- `log/outputs/`: full command outputs
- `log/manifest.json`: one summary per session, for evals and self-improvement loops to read

## Not yet

These are not built yet: streaming output, OpenAI Responses API, extended-thinking defaults, a Modal sandbox
runner, OpenTelemetry/Langfuse export, the eval suite, and the self-improvement loop. That loop will use a
fail-closed promotion gate, an idea taken from AgentQuant.
