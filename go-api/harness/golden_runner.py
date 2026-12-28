#!/usr/bin/env python3
"""Golden HTTP & SSE Differential Runner (Record against Python 1.0, Verify against go-api).

Usage:
  Record: python3 harness/golden_runner.py --mode record --target http://127.0.0.1:5001 --slice S08
  Verify: python3 harness/golden_runner.py --mode verify --target http://127.0.0.1:5001 --slice S00
"""
from __future__ import annotations

import argparse
import json
import sys
import urllib.error
import urllib.request
from pathlib import Path
from typing import Any

ROOT = Path(__file__).resolve().parents[1]
FIXTURES_DIR = ROOT / "golden" / "fixtures"


def strip_ignored(obj: Any, ignore: set[str]) -> Any:
    if isinstance(obj, dict):
        return {k: strip_ignored(v, ignore) for k, v in obj.items() if k not in ignore}
    if isinstance(obj, list):
        return [strip_ignored(x, ignore) for x in obj]
    return obj


def do_request(target: str, case: dict[str, Any]) -> tuple[int, dict[str, str], Any]:
    url = target.rstrip("/") + case["path"]
    method = case.get("method", "GET").upper()
    headers = dict(case.get("headers", {}))
    body_bytes = None
    if "body" in case and case["body"] is not None:
        body_bytes = json.dumps(case["body"]).encode("utf-8")
        headers.setdefault("Content-Type", "application/json")

    req = urllib.request.Request(url, data=body_bytes, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=30) as resp:
            status = resp.status
            resp_headers = {k.lower(): v for k, v in resp.headers.items()}
            raw = resp.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as exc:
        status = exc.code
        resp_headers = {k.lower(): v for k, v in exc.headers.items()}
        raw = exc.read().decode("utf-8", errors="replace")

    if case.get("sse"):
        events = []
        for chunk in raw.split("\n\n"):
            chunk = chunk.strip()
            if not chunk or chunk == "event: ping":
                continue
            if chunk.startswith("data:"):
                payload = chunk[5:].strip()
                try:
                    events.append(json.loads(payload))
                except json.JSONDecodeError:
                    events.append({"_raw": payload})
        return status, resp_headers, events

    try:
        return status, resp_headers, json.loads(raw)
    except json.JSONDecodeError:
        return status, resp_headers, raw


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--mode", choices=("record", "verify"), required=True)
    parser.add_argument("--target", required=True, help="Base URL, e.g. http://127.0.0.1:5001")
    parser.add_argument("--slice", required=True, help="Slice ID prefix, e.g. S00, S08")
    args = parser.parse_args()

    fixture_files = sorted(FIXTURES_DIR.glob(f"{args.slice}_*.json"))
    if not fixture_files:
        print(f"[golden] No HTTP/SSE fixtures for slice {args.slice}; skipping HTTP diff.")
        return 0

    failures = 0
    total = 0
    for fpath in fixture_files:
        spec = json.loads(fpath.read_text(encoding="utf-8"))
        cases = spec.get("cases", [])
        changed = False
        for case in cases:
            total += 1
            name = case["name"]
            status, _headers, parsed = do_request(args.target, case)
            ignore = set(case.get("ignore_fields", []))
            if args.mode == "record":
                case["expect_status"] = status
                if case.get("sse"):
                    case["expect_events"] = [e.get("event") for e in parsed if isinstance(e, dict)]
                else:
                    case["expect_body"] = strip_ignored(parsed, ignore)
                changed = True
                print(f"[record] {fpath.name}::{name} -> status={status}")
            else:
                want_status = case["expect_status"]
                if status != want_status:
                    print(f"[FAIL] {fpath.name}::{name}: status={status} want={want_status} body={parsed}")
                    failures += 1
                    continue
                if case.get("sse"):
                    got_events = [e.get("event") for e in parsed if isinstance(e, dict)]
                    want_events = case.get("expect_events", [])
                    if got_events != want_events:
                        print(f"[FAIL] {fpath.name}::{name}: events={got_events} want={want_events}")
                        failures += 1
                        continue
                else:
                    got_body = strip_ignored(parsed, ignore)
                    want_body = strip_ignored(case.get("expect_body"), ignore)
                    if got_body != want_body:
                        print(f"[FAIL] {fpath.name}::{name}: body={got_body} want={want_body}")
                        failures += 1
                        continue
                print(f"[PASS] {fpath.name}::{name}")
        if changed:
            fpath.write_text(json.dumps(spec, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")

    if failures:
        print(f"[golden] FAILED {failures}/{total} cases for {args.slice}.")
        return 1
    print(f"[golden] PASSED {total}/{total} cases for {args.slice}.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
