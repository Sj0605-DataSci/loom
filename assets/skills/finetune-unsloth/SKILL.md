---
name: finetune-unsloth
description: Fine-tuning an open-weight model with Unsloth (LoRA) on loom's own session traces or any chat dataset, then serving it to loom.
---

# finetune-unsloth

The pieces:

1. **Data.** `loom tool traces --out sft.jsonl` exports finished sessions, one per line, as
   `{"messages": [...], "tools": [...]}` in Chat Completions form with tool calls. Filter with `--status`
   and `--model`. Any other chat-format JSONL works too.
2. **Training.** `train.py` (next to this file) is a LoRA fine-tune with Unsloth and TRL. It applies the model's own
   chat template, tools included. It needs a CUDA GPU: the Linux machine, or Modal
   (`loom modal --gpu L4 --pip unsloth -- ...`, or `modal run` your own wrapper).
   `python train.py --data sft.jsonl --model unsloth/Qwen3-8B --out out/`
3. **Serving.** `--gguf q4_k_m` writes a GGUF to `out/gguf/`. Load it into Ollama with a Modelfile
   (`FROM ./<file>.gguf`; recent Unsloth versions write one there), `ollama create my-agent -f Modelfile`, then
   `loom --model ollama/my-agent`.
   `--merged` writes 16-bit weights for vLLM: `vllm serve out/merged --enable-auto-tool-choice
   --tool-call-parser hermes`, then `loom --model vllm/out/merged`.

Check a fine-tune the way you'd check any change: run the eval suite (`loom eval`) on the base model and on the
tuned one, and compare.
