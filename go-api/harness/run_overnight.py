#!/usr/bin/env python3
"""Autonomous Overnight Orchestrator for Dify 1.0 -> go-api Vertical Slices.

Reads spec/TASKS.yaml, executes ready slices one-by-one in fresh coding-agent invocations,
validates every slice externally via harness/verify_slice.sh (never trusting agent self-report),
retries up to max_retries_per_slice with compressed failure diffs, parks blocked slices on
`blocked/<slice>` branches instead of looping forever, and writes MORNING_REPORT.md.

Configure the coding agent CLI via AGENT_CMD environment variable (defaults to dry-run check).
Example:
  AGENT_CMD='codex exec --full-auto "{prompt}"' python3 harness/run_overnight.py
  AGENT_CMD='claude -p "{prompt}" --permission-mode acceptEdits' python3 harness/run_overnight.py
"""
from __future__ import annotations

import datetime as dt
import os
import shlex
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
TASKS_FILE = ROOT / "spec" / "TASKS.yaml"
REPORT_FILE = ROOT / "MORNING_REPORT.md"


def parse_tasks_simple(path: Path) -> list[dict]:
    """Minimal zero-dependency parser for spec/TASKS.yaml."""
    slices: list[dict] = []
    cur: dict | None = None
    cur_list_key: str | None = None
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.rstrip()
        if not line.strip() or line.strip().startswith("#"):
            continue
        if line.startswith("  - id: "):
            if cur:
                slices.append(cur)
            cur = {"id": line.split(":", 1)[1].strip(), "depends_on": [], "python_references": [], "deliverables": []}
            cur_list_key = None
        elif cur is not None:
            if line.startswith("    name: "):
                cur["name"] = line.split(":", 1)[1].strip().strip('"')
                cur_list_key = None
            elif line.startswith("    wave: "):
                cur["wave"] = int(line.split(":", 1)[1].strip())
                cur_list_key = None
            elif line.startswith("    status: "):
                cur["status"] = line.split(":", 1)[1].strip()
                cur_list_key = None
            elif line.startswith("    bounded_context: "):
                cur["bounded_context"] = line.split(":", 1)[1].strip()
                cur_list_key = None
            elif line.startswith("    depends_on: "):
                val = line.split(":", 1)[1].strip().strip("[]")
                cur["depends_on"] = [x.strip() for x in val.split(",") if x.strip()]
                cur_list_key = None
            elif line.startswith("    exit_gate: "):
                cur["exit_gate"] = line.split(":", 1)[1].strip().strip('"')
                cur_list_key = None
            elif line.startswith("    python_references:"):
                cur_list_key = "python_references"
            elif line.startswith("    deliverables:"):
                cur_list_key = "deliverables"
            elif line.startswith("      - ") and cur_list_key:
                cur[cur_list_key].append(line.strip()[2:].strip().strip('"'))
    if cur:
        slices.append(cur)
    return slices


def build_prompt(s: dict, last_error: str = "") -> str:
    refs = "\n".join(f"- ../{p}" for p in s["python_references"])
    delivs = "\n".join(f"- {d}" for d in s["deliverables"])
    prompt = (
        f"You are executing slice {s['id']} ({s['name']}) of the Dify 1.0 -> Go rewrite in `go-api/`.\n"
        f"Bounded context: `internal/{s['bounded_context']}/`.\n\n"
        f"MANDATORY RULES:\n"
        f"1. Read `go-api/AGENTS.md`, `go-api/spec/COMPATIBILITY.md`, `go-api/spec/schema.sql`, and `go-api/spec/FORBIDDEN_SCOPE.yaml` first.\n"
        f"2. NEVER edit `spec/`, `golden/`, or `harness/` (hash-locked).\n"
        f"3. Study these Python reference files for exact behavior:\n{refs}\n\n"
        f"DELIVERABLES:\n{delivs}\n\n"
        f"DONE DEFINITION: Run `{s['exit_gate']}` inside `go-api/` until it exits 0 with zero warnings.\n"
    )
    if last_error:
        prompt += f"\nPREVIOUS ATTEMPT FAILED THE VERIFICATION GATE. FIX THESE EXACT ERRORS:\n```\n{last_error[-3500:]}\n```\n"
    return prompt


def run_gate(slice_id: str) -> tuple[bool, str]:
    proc = subprocess.run(
        [str(ROOT / "harness" / "verify_slice.sh"), slice_id],
        cwd=str(ROOT),
        text=True,
        capture_output=True,
    )
    return proc.returncode == 0, (proc.stdout + "\n" + proc.stderr).strip()


def write_report(results: list[dict]) -> None:
    lines = [
        f"# go-api Overnight Rewrite Report ({dt.datetime.now().strftime('%Y-%m-%d %H:%M:%S')})",
        "",
        "| Slice | Name | Result | Attempts | Notes |",
        "|---|---|---|---|---|",
    ]
    for r in results:
        lines.append(f"| `{r['id']}` | {r['name']} | **{r['result']}** | {r['attempts']} | {r['note']} |")
    REPORT_FILE.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(f"Updated {REPORT_FILE}")


def main() -> int:
    slices = parse_tasks_simple(TASKS_FILE)
    agent_cmd_tpl = os.environ.get("AGENT_CMD", "").strip()
    max_retries = int(os.environ.get("MAX_RETRIES", "3"))

    if not agent_cmd_tpl:
        print("DRY-RUN MODE (set AGENT_CMD to launch live overnight execution).")
        print(f"Loaded {len(slices)} slices from spec/TASKS.yaml:")
        for s in slices:
            print(f"  Wave {s['wave']} | {s['id']} [{s['status']:7s}] deps={s['depends_on']} -> {s['name']}")
        return 0

    # Ensure spec hashes are locked before launching autonomous agents
    subprocess.run(["python3", str(ROOT / "harness" / "lock_spec_hashes.py"), "--verify"], check=True)

    done_ids = {s["id"] for s in slices if s["status"] == "done"}
    blocked_ids: set[str] = set()
    report_rows: list[dict] = [
        {"id": s["id"], "name": s["name"], "result": "PRE-DONE", "attempts": 0, "note": "Completed in Wave 0"}
        for s in slices if s["status"] == "done"
    ]

    while True:
        ready = [
            s for s in slices
            if s["id"] not in done_ids
            and s["id"] not in blocked_ids
            and all(dep in done_ids for dep in s["depends_on"])
        ]
        if not ready:
            break
        s = ready[0]
        last_err = ""
        passed = False
        for attempt in range(1, max_retries + 1):
            print(f"\n>>> Running {s['id']} ({s['name']}) attempt {attempt}/{max_retries}...")
            prompt = build_prompt(s, last_err)
            cmd = agent_cmd_tpl.replace("{prompt}", shlex.quote(prompt))
            subprocess.run(cmd, shell=True, cwd=str(ROOT.parent))
            ok, output = run_gate(s["id"])
            if ok:
                passed = True
                subprocess.run(["git", "add", "go-api/"], cwd=str(ROOT.parent), check=True)
                subprocess.run(
                    ["git", "commit", "-m", f"feat(go-api): complete slice {s['id']} - {s['name']}"],
                    cwd=str(ROOT.parent),
                    check=True,
                )
                done_ids.add(s["id"])
                report_rows.append({"id": s["id"], "name": s["name"], "result": "PASSED", "attempts": attempt, "note": "Committed cleanly"})
                break
            last_err = output
            print(f"<<< {s['id']} attempt {attempt} FAILED gate.")

        if not passed:
            blocked_ids.add(s["id"])
            branch = f"blocked/{s['id'].lower()}"
            subprocess.run(["git", "checkout", "-B", branch], cwd=str(ROOT.parent))
            subprocess.run(["git", "add", "go-api/"], cwd=str(ROOT.parent))
            subprocess.run(["git", "commit", "-m", f"wip(go-api): blocked slice {s['id']}"], cwd=str(ROOT.parent))
            subprocess.run(["git", "checkout", "-"], cwd=str(ROOT.parent))
            report_rows.append({"id": s["id"], "name": s["name"], "result": "BLOCKED", "attempts": max_retries, "note": f"Saved to {branch}"})

        write_report(report_rows)

    write_report(report_rows)
    return 0 if not blocked_ids else 1


if __name__ == "__main__":
    raise SystemExit(main())
