"""LoRA fine-tune of an open-weight model on chat-format JSONL with tool calls, using Unsloth.

    python train.py --data sft.jsonl --model unsloth/Qwen3-8B --out out/ [--gguf q4_k_m] [--merged]

Each line: {"messages": [...Chat Completions messages...], "tools": [...]}, as `loom tool traces` writes.
"""
import argparse
import json

from unsloth import FastLanguageModel  # import first: it patches transformers
from datasets import Dataset
from trl import SFTConfig, SFTTrainer


def load(path):
    rows = []
    with open(path) as f:
        for line in f:
            ex = json.loads(line)
            for m in ex["messages"]:
                # Chat templates expect tool-call arguments as objects, not JSON text.
                for c in m.get("tool_calls") or []:
                    if isinstance(c["function"].get("arguments"), str):
                        c["function"]["arguments"] = json.loads(c["function"]["arguments"] or "{}")
            rows.append(ex)
    return rows


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--data", required=True)
    ap.add_argument("--model", default="unsloth/Qwen3-8B")
    ap.add_argument("--out", default="out")
    ap.add_argument("--max-seq-length", type=int, default=32768)
    ap.add_argument("--epochs", type=float, default=1)
    ap.add_argument("--lr", type=float, default=2e-4)
    ap.add_argument("--rank", type=int, default=16)
    ap.add_argument("--gguf", default="", help="also export GGUF with this quantization, e.g. q4_k_m")
    ap.add_argument("--merged", action="store_true", help="also export merged 16-bit weights (vLLM)")
    a = ap.parse_args()

    model, tokenizer = FastLanguageModel.from_pretrained(a.model, max_seq_length=a.max_seq_length, load_in_4bit=True)
    model = FastLanguageModel.get_peft_model(
        model, r=a.rank, lora_alpha=a.rank, lora_dropout=0,
        target_modules=["q_proj", "k_proj", "v_proj", "o_proj", "gate_proj", "up_proj", "down_proj"],
        use_gradient_checkpointing="unsloth")

    def render(ex):
        return {"text": tokenizer.apply_chat_template(ex["messages"], tools=ex.get("tools"), tokenize=False)}

    data = Dataset.from_list(load(a.data)).map(render, remove_columns=["messages", "tools", "meta"])
    trainer = SFTTrainer(
        model=model, processing_class=tokenizer, train_dataset=data,
        args=SFTConfig(output_dir=a.out, dataset_text_field="text", max_length=a.max_seq_length,
                       per_device_train_batch_size=1, gradient_accumulation_steps=8, num_train_epochs=a.epochs,
                       learning_rate=a.lr, lr_scheduler_type="cosine", warmup_ratio=0.03, logging_steps=5,
                       bf16=True, save_strategy="epoch", report_to="none"))
    trainer.train()

    model.save_pretrained(f"{a.out}/lora")
    tokenizer.save_pretrained(f"{a.out}/lora")
    if a.merged:
        model.save_pretrained_merged(f"{a.out}/merged", tokenizer, save_method="merged_16bit")
    if a.gguf:
        model.save_pretrained_gguf(f"{a.out}/gguf", tokenizer, quantization_method=a.gguf)


if __name__ == "__main__":
    main()
