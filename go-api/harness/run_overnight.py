#!/usr/bin/env python3
"""Autonomous Overnight Orchestrator for Dify 1.21.1 -> go-api Vertical Slices.

Reads spec/TASKS.yaml, executes ready slices one-by-one in fresh coding-agent invocations,
validates every slice externally via harness/verify_slice.sh (never trusting agent self-report),
retries up to max_retries_per_slice with compressed failure diffs, parks blocked slices on
`blocked/<slice>` branches instead of looping forever, and writes MORNING_REPORT.md.

Configure the coding agent CLI via AGENT_CMD environment variable (defaults to dry-run check).
Example:
  AGENT_CMD='codex exec --full-auto "{prompt}"' make overnight
  AGENT_CMD='claude -p "{prompt}" --permission-mode acceptEdits' make overnight
"""

from __future__ import annotations

import datetime as dt
import os
import shlex
import subprocess
import sys

from lock_spec_hashes import LOCK_FILE, ROOT, compute_hashes, tree_hashes
from verify_slice import load_plan

REPORT_FILE = ROOT / "MORNING_REPORT.md"
GRAPHON_CORPUS = ROOT / "internal/workflow/parity/testdata"


def completion_subject(task: dict) -> str:
    return f"feat(go-api): complete slice {task['id']} - {task['name']}"


def recorded_slices(slices: list[dict]) -> set[str]:
    """Use only reachable commits on this branch as restart hints. Reverify before use."""
    history = subprocess.check_output(
        ["git", "log", "--format=%s", "--grep=^feat(go-api): complete slice ", "--", "."],
        cwd=ROOT,
        text=True,
    )
    subjects = set(history.splitlines())
    recorded = set()
    for task in slices:
        if task["status"] == "done" or (
            completion_subject(task) in subjects and recorded.issuperset(task["depends_on"])
        ):
            recorded.add(task["id"])
    return recorded


def check_clean_start() -> None:
    if subprocess.check_output(["git", "status", "--porcelain", "--", "."], cwd=ROOT):
        raise RuntimeError("Uncommitted go-api changes found. Preserve them separately before starting a run.")


def build_prompt(s: dict, last_error: str = "") -> str:
    refs = "\n".join(f"- {p}" for p in s["references"])
    delivs = "\n".join(f"- {d}" for d in s["deliverables"])
    tests = "\n".join(f"- internal/{t}" for t in s["required_tests"])
    prompt = (
        f"You are executing slice {s['id']} ({s['name']}) of the Dify 1.21.1 -> Go rewrite in `go-api/`.\n"
        f"Bounded context: `internal/{s['bounded_context']}/`.\n\n"
        f"MANDATORY RULES:\n"
        f"1. Read `go-api/AGENTS.md` and the compatibility, Graphon, schema, scope and task files in `go-api/spec/`.\n"
        f"2. NEVER edit go-api/AGENTS.md, spec/, golden/ or harness/ (hash-locked). Only G00 may write the Graphon reference corpus.\n"
        f"3. Resolve graphon/ paths inside the API's pinned Python distribution. Study these references for exact behavior:\n{refs}\n\n"
        f"DELIVERABLES:\n{delivs}\n\n"
        f"REQUIRED GO TESTS (package subtree/TestName, assert real behavior):\n{tests}\n\n"
        f"DONE DEFINITION: Run `{s['exit_gate']}` inside `go-api/` until it exits 0 with zero warnings.\n"
    )
    if last_error:
        prompt += f"\nPREVIOUS ATTEMPT FAILED THE VERIFICATION GATE. FIX THESE EXACT ERRORS:\n```\n{last_error[-3500:]}\n```\n"
    return prompt


def run_gate(slice_id: str) -> tuple[bool, str]:
    proc = subprocess.run(
        [str(ROOT / "harness" / "verify_slice.sh"), slice_id],
        check=False,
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
    plan = load_plan()
    slices = plan["slices"]
    done_ids = recorded_slices(slices)
    agent_cmd_tpl = os.environ.get("AGENT_CMD", "").strip()
    max_retries = int(os.getenv("MAX_RETRIES", plan["max_retries_per_slice"]))

    if not agent_cmd_tpl:
        print("DRY-RUN MODE (set AGENT_CMD to launch live overnight execution).")
        print(f"Loaded {len(slices)} slices from spec/TASKS.yaml:")
        for s in slices:
            status = "recorded" if s["id"] in done_ids else "pending"
            print(f"  Wave {s['wave']} | {s['id']} [{status:8s}] deps={s['depends_on']} -> {s['name']}")
        return 0

    if max_retries < 1 or "{prompt}" not in agent_cmd_tpl:
        raise ValueError("expected MAX_RETRIES >= 1 and AGENT_CMD containing {prompt}")
    check_clean_start()
    subprocess.run(
        [sys.executable, str(ROOT / "harness/lock_spec_hashes.py"), "--verify"],
        check=True,
    )
    # Snapshot outside the child process. Rewriting the hash file cannot legitimize a changed gate.
    locked = LOCK_FILE.read_bytes(), compute_hashes()

    def verify_integrity(corpus: dict[str, str] | None) -> None:
        if locked != (LOCK_FILE.read_bytes(), compute_hashes()):
            raise RuntimeError("Protected files changed during execution. Stopped before staging changes.")
        if corpus is not None and corpus != tree_hashes(GRAPHON_CORPUS):
            raise RuntimeError("Graphon reference corpus changed outside G00. Stopped before staging changes.")

    for sid in (s["id"] for s in slices if s["id"] in done_ids):
        ok, output = run_gate(sid)
        if not ok:
            print(output, file=sys.stderr)
            return 1
    blocked_ids: set[str] = set()
    report_rows: list[dict] = [
        {
            "id": s["id"],
            "name": s["name"],
            "result": "PRE-DONE",
            "attempts": 0,
            "note": "Verified before launch",
        }
        for s in slices
        if s["id"] in done_ids
    ]

    while True:
        ready = [
            s
            for s in slices
            if s["id"] not in done_ids
            and s["id"] not in blocked_ids
            and all(dep in done_ids for dep in s["depends_on"])
        ]
        if not ready:
            break
        s = ready[0]
        corpus = tree_hashes(GRAPHON_CORPUS)
        if s["id"] == "G00" and not corpus:
            corpus = None
        last_err = ""
        passed = False
        for attempt in range(1, max_retries + 1):
            print(f"\n>>> Running {s['id']} ({s['name']}) attempt {attempt}/{max_retries}...")
            prompt = build_prompt(s, last_err)
            cmd = [part.replace("{prompt}", prompt) for part in shlex.split(agent_cmd_tpl)]
            result = subprocess.run(cmd, cwd=ROOT.parent, check=False)
            verify_integrity(corpus)
            if result.returncode:
                last_err = f"agent exited with status {result.returncode}"
                continue
            ok, output = run_gate(s["id"])
            verify_integrity(corpus)
            if ok:
                passed = True
                subprocess.run(["git", "add", "go-api/"], cwd=str(ROOT.parent), check=True)
                subprocess.run(
                    [
                        "git",
                        "commit",
                        "-m",
                        completion_subject(s),
                        "--",
                        "go-api/",
                    ],
                    cwd=str(ROOT.parent),
                    check=True,
                )
                done_ids.add(s["id"])
                report_rows.append(
                    {
                        "id": s["id"],
                        "name": s["name"],
                        "result": "PASSED",
                        "attempts": attempt,
                        "note": "Committed cleanly",
                    }
                )
                break
            last_err = output
            print(f"<<< {s['id']} attempt {attempt} FAILED gate.")

        if not passed:
            blocked_ids.add(s["id"])
            branch = f"blocked/{s['id'].lower()}-{dt.datetime.now():%Y%m%d%H%M%S}"
            status = subprocess.run(
                ["git", "status", "--porcelain", "--", "go-api/"],
                cwd=ROOT.parent,
                text=True,
                capture_output=True,
                check=True,
            )
            note = "No changes to save"
            if status.stdout:
                subprocess.run(["git", "checkout", "-b", branch], cwd=ROOT.parent, check=True)
                subprocess.run(["git", "add", "go-api/"], cwd=ROOT.parent, check=True)
                subprocess.run(
                    [
                        "git",
                        "commit",
                        "-m",
                        f"wip(go-api): blocked slice {s['id']}",
                        "--",
                        "go-api/",
                    ],
                    cwd=ROOT.parent,
                    check=True,
                )
                subprocess.run(["git", "checkout", "-"], cwd=ROOT.parent, check=True)
                note = f"Saved to {branch}"
            report_rows.append(
                {
                    "id": s["id"],
                    "name": s["name"],
                    "result": "BLOCKED",
                    "attempts": max_retries,
                    "note": note,
                }
            )

        write_report(report_rows)

    for s in slices:
        if s["id"] not in done_ids | blocked_ids:
            blocked_ids.add(s["id"])
            report_rows.append(
                {
                    "id": s["id"],
                    "name": s["name"],
                    "result": "BLOCKED",
                    "attempts": 0,
                    "note": "Prerequisites failed: " + ", ".join(sorted(set(s["depends_on"]) - done_ids)),
                }
            )
    write_report(report_rows)
    return 0 if not blocked_ids else 1


if __name__ == "__main__":
    raise SystemExit(main())
