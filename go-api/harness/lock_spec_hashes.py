#!/usr/bin/env python3
"""Lock or verify SHA-256 hashes of spec/, golden/, harness/ and AGENTS.md to prevent overnight test tampering."""

from __future__ import annotations

import argparse
import hashlib
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
LOCK_FILE = ROOT / "harness" / "spec_hashes.sha256"
LOCK_DIRS = ("spec", "golden", "harness")


def tree_hashes(base: Path) -> dict[str, str]:
    return {
        p.relative_to(ROOT).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
        for p in sorted(base.rglob("*"))
        if p.is_file() and p != LOCK_FILE and "__pycache__" not in p.parts
    }


def compute_hashes() -> dict[str, str]:
    out = {"AGENTS.md": hashlib.sha256((ROOT / "AGENTS.md").read_bytes()).hexdigest()}
    for d in LOCK_DIRS:
        out.update(tree_hashes(ROOT / d))
    return out


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "--verify",
        action="store_true",
        help="Verify current files match spec_hashes.sha256",
    )
    args = parser.parse_args()

    current = compute_hashes()
    if not args.verify:
        lines = [f"{h}  {rel}" for rel, h in sorted(current.items())]
        LOCK_FILE.write_text("\n".join(lines) + "\n", encoding="utf-8")
        print(f"Locked {len(lines)} protected files into {LOCK_FILE.relative_to(ROOT)}")
        return 0

    if not LOCK_FILE.exists():
        print(f"ERROR: {LOCK_FILE} not found; run `make lock-spec` first.")
        return 1

    expected: dict[str, str] = {}
    for line in LOCK_FILE.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        h, rel = line.split("  ", 1)
        expected[rel] = h

    mismatches = []
    for rel, h in expected.items():
        if current.get(rel) != h:
            mismatches.append(f"MODIFIED/MISSING: {rel}")
    for rel in current:
        if rel not in expected:
            mismatches.append(f"UNEXPECTED NEW FILE: {rel}")

    if mismatches:
        print("PROTECTED FILES CHANGED:")
        for m in mismatches:
            print("  -", m)
        return 1

    print(f"Harness, spec & golden integrity VERIFIED ({len(expected)} files unchanged).")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
