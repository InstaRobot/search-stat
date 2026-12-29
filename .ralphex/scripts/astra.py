#!/usr/bin/env python3
"""Bridge ralphex's Claude-compatible phase slot to Codex exec."""

import argparse
import json
import subprocess
import sys
import tempfile


def emit(**event):
    print(json.dumps(event, ensure_ascii=False), flush=True)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--model", required=True)
    parser.add_argument("--effort", required=True)
    parser.add_argument("--print", "-p", action="store_true")
    parser.add_argument("--output-format", choices=["stream-json"])
    args = parser.parse_args()
    prompt = sys.stdin.read()
    if not prompt.strip():
        sys.exit("Missing ralphex prompt")

    # ralphex expands its agent templates for the slot, not the underlying CLI.
    if "Use the Task tool to launch" in prompt:
        prompt = "\n".join(line for line in prompt.splitlines()
                           if not line.startswith("Under claude executor:"))
        prompt = prompt.replace("Use the Task tool to launch a general-purpose agent",
                                "Use spawn_agent with inherited model and reasoning effort")

    command = ["codex", "exec", "--json", "--approve-for-me",
               "--model", args.model, "--effort", args.effort, "-"]
    last = ""
    failure = None
    # A file on stdin avoids pipe deadlocks for long review prompts.
    with tempfile.TemporaryFile(mode="w+", encoding="utf-8") as source:
        source.write(prompt)
        source.seek(0)
        with subprocess.Popen(command, stdin=source, stdout=subprocess.PIPE,
                              encoding="utf-8") as proc:
            for line in proc.stdout:
                event = json.loads(line)
                if event["type"] == "turn.failed":
                    failure = event.get("error", {}).get("message") or "Codex turn failed"
                item = event.get("item", {})
                if event["type"] == "item.completed" and item.get("type") == "agent_message":
                    last = item["text"]
                    # Only the successful final result may signal phase completion.
                    if "<<<RALPHEX:" not in last:
                        emit(type="assistant", message={"content": [{"type": "text", "text": last}]})
    if proc.returncode or failure or not last.strip():
        sys.exit(failure or f"Codex failed or returned no message (exit {proc.returncode})")
    # ralphex reads signals in assistant events once any progress was emitted.
    if "<<<RALPHEX:" in last:
        emit(type="assistant", message={"content": [{"type": "text", "text": last}]})
    emit(type="result", subtype="success", is_error=False, result=last)


if __name__ == "__main__":
    main()
