#!/usr/bin/env python3
"""Record or verify Dify JSON responses and ordered SSE payloads.

Usage:
  python3 harness/golden_runner.py --mode record --target http://127.0.0.1:5001 --slice S08
  python3 harness/golden_runner.py --mode verify --target http://127.0.0.1:5001 --slice S00

Each fixture declares its slice and a nonempty list of cases. Verify requires
expect_status and either expect_body or, for sse=true, expect_events containing
full JSON objects. Optional expect_headers matches selected header values. canonical_json enforces exact compact bytes.
ignore_fields masks dynamic scalar values by key, retaining presence and type.
"""

from __future__ import annotations

import argparse
import http.client
import json
import re
import sys
from contextlib import closing
from pathlib import Path
from typing import Any, BinaryIO
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parents[1]
FIXTURES_DIR = ROOT / "golden" / "fixtures"


def require(condition: bool, message: str) -> None:
    if not condition:
        raise ValueError(message)


def parse_json(raw: bytes) -> Any:
    def unique_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
        obj = dict(pairs)
        require(len(obj) == len(pairs), "duplicate JSON key")
        return obj

    def reject_constant(value: str) -> None:
        raise ValueError(f"invalid JSON number {value}")

    return json.loads(
        raw.decode("utf-8"),
        object_pairs_hook=unique_keys,
        parse_constant=reject_constant,
    )


def check_canonical(raw: bytes, payload: Any) -> None:
    # Match controllers/common/access_response.py, including JS separators.
    text = json.dumps(
        payload,
        sort_keys=True,
        ensure_ascii=False,
        separators=(",", ":"),
        allow_nan=False,
    )
    text = text.replace("\u2028", r"\u2028").replace("\u2029", r"\u2029")
    require(raw == text.encode("utf-8"), "noncanonical JSON bytes")


def mask_dynamic(obj: Any, ignore: set[str]) -> Any:
    if isinstance(obj, list):
        return [mask_dynamic(item, ignore) for item in obj]
    if not isinstance(obj, dict):
        return obj
    masked = {}
    for key, value in obj.items():
        if key in ignore:
            require(
                type(value) in (str, int, float),
                f"ignore_fields requires a string or number for {key}",
            )
            masked[key] = "<dynamic>" if isinstance(value, str) else type(value)(0)
        else:
            masked[key] = mask_dynamic(value, ignore)
    return masked


def compare(actual: Any, expected: Any, label: str) -> None:
    # Python equality alone would accept True for 1, including in nested JSON.
    got = json.dumps(actual, sort_keys=True, allow_nan=False)
    want = json.dumps(expected, sort_keys=True, allow_nan=False)
    require(got == want, f"{label} differs from fixture")


def check_event(payload: Any) -> None:
    require(
        isinstance(payload, dict)
        and len(payload) > 1
        and isinstance(payload.get("event"), str)
        and bool(payload["event"].strip())
        and payload["event"] != "ping",
        "expected a full SSE JSON object with an event name and payload",
    )


def check_case(case: dict[str, Any], record: bool) -> None:
    unknown = case.keys() - {
        "name",
        "description",
        "method",
        "path",
        "headers",
        "body",
        "sse",
        "ignore_fields",
        "canonical_json",
        "expect_status",
        "expect_headers",
        "expect_body",
        "expect_events",
    }
    require(not unknown, f"unknown case fields {sorted(unknown)}")
    path = case.get("path")
    require(
        isinstance(path, str) and re.fullmatch(r"/(?!/)[^\s#]*", path) is not None,
        "invalid request path",
    )
    method = case.get("method", "GET")
    require(
        isinstance(method, str) and method.upper() in {"GET", "POST", "PUT", "PATCH", "DELETE"},
        "invalid method",
    )
    require(isinstance(case.get("sse", False), bool), "sse must be a boolean")
    for field in ("headers", "expect_headers"):
        headers = case.get(field, {})
        require(
            isinstance(headers, dict)
            and all(re.fullmatch(r"[!#$%&'*+.^_`|~0-9a-zA-Z-]+", k) and isinstance(v, str) for k, v in headers.items())
            and len({k.lower() for k in headers}) == len(headers),
            f"invalid {field}",
        )
    ignore = case.get("ignore_fields", [])
    require(
        isinstance(ignore, list) and all(isinstance(k, str) and k.strip() and k != "event" for k in ignore),
        "invalid ignore_fields",
    )
    require(
        isinstance(case.get("canonical_json", False), bool),
        "canonical_json must be a boolean",
    )
    if case.get("canonical_json"):
        require(not ignore and not case.get("sse"), "canonical_json requires unmasked JSON")
    if case.get("sse"):
        require("expect_body" not in case, "SSE cases use expect_events")
    else:
        require("expect_events" not in case, "JSON cases use expect_body")
    if record:
        return
    status = case.get("expect_status")
    require(type(status) is int and 100 <= status <= 599, "missing or invalid expect_status")
    if case.get("sse"):
        events = case.get("expect_events")
        require(
            status == 200 and isinstance(events, list) and bool(events),
            "expected status 200 and nonempty expect_events",
        )
        for payload in events:
            check_event(payload)
    else:
        require("expect_body" in case, "missing expect_body")


def read_events(response: http.client.HTTPResponse | BinaryIO, ignore: set[str], expected: list | None) -> list:
    events = []
    frame = 0
    while line := response.readline():
        frame += 1
        require(
            line.endswith(b"\n") and response.readline() == b"\n",
            f"invalid SSE delimiter at frame {frame}",
        )
        if line == b"event: ping\n":
            continue
        require(
            line.startswith(b"data: ") and b"\r" not in line,
            f"invalid SSE frame {frame}",
        )
        payload = parse_json(line[6:])
        check_event(payload)
        payload = mask_dynamic(payload, ignore)
        if expected is not None:
            require(len(events) < len(expected), f"extra SSE frame {frame}")
            compare(
                payload,
                mask_dynamic(expected[len(events)], ignore),
                f"SSE frame {frame}",
            )
        events.append(payload)
    require(bool(events), "no SSE data frames")
    require(expected is None or len(events) == len(expected), "missing SSE data frames")
    return events


def run_case(target: str, case: dict[str, Any], record: bool) -> None:
    check_case(case, record)
    base = urlsplit(target)
    require(
        base.scheme in ("http", "https") and bool(base.netloc) and not base.query and not base.fragment,
        "invalid target",
    )
    connection = http.client.HTTPSConnection if base.scheme == "https" else http.client.HTTPConnection
    headers = {k.lower(): v for k, v in case.get("headers", {}).items()}
    body = None
    if "body" in case:
        body = json.dumps(case["body"], allow_nan=False).encode("utf-8")
        headers.setdefault("content-type", "application/json")

    # Keep the original status, including redirects and HTTP errors.
    with closing(connection(base.netloc, timeout=30)) as client:
        client.request(
            case.get("method", "GET").upper(),
            base.path.rstrip("/") + case["path"],
            body,
            headers,
        )
        with client.getresponse() as response:
            if record:
                case["expect_status"] = response.status
            require(
                response.status == case["expect_status"],
                f"status={response.status}, expected {case['expect_status']}",
            )
            for key, value in case.get("expect_headers", {}).items():
                values = response.headers.get_all(key, [])
                require(len(values) == 1, f"missing or duplicate response header {key}")
                if record:
                    case["expect_headers"][key] = values[0]
                else:
                    require(
                        values[0] == value,
                        f"response header {key} differs from fixture",
                    )

            require(
                len(response.headers.get_all("Content-Type", [])) == 1,
                "missing or duplicate Content-Type",
            )
            mime = response.headers.get_content_type()
            require(
                response.headers.get_content_charset("utf-8") == "utf-8",
                "expected UTF-8 charset",
            )
            ignore = set(case.get("ignore_fields", []))
            if case.get("sse"):
                require(
                    response.status == 200 and mime == "text/event-stream",
                    "expected HTTP 200 text/event-stream",
                )
                events = read_events(response, ignore, None if record else case["expect_events"])
                if record:
                    case["expect_events"] = events
            else:
                require(
                    mime == "application/json" or mime.endswith("+json"),
                    "expected JSON Content-Type",
                )
                raw = response.read()
                parsed = mask_dynamic(parse_json(raw), ignore)
                if case.get("canonical_json"):
                    check_canonical(raw, parsed)
                if record:
                    case["expect_body"] = parsed
                else:
                    compare(parsed, mask_dynamic(case["expect_body"], ignore), "JSON body")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--mode", choices=("record", "verify"), required=True)
    parser.add_argument("--target", required=True, help="Base URL, e.g. http://127.0.0.1:5001")
    parser.add_argument("--slice", required=True, help="Slice ID prefix, e.g. S00, S08")
    args = parser.parse_args(argv)
    record = args.mode == "record"
    context = args.slice
    total = 0
    pending = {}
    try:
        require(re.fullmatch(r"S[0-9]+", args.slice) is not None, "invalid slice ID")
        files = sorted(FIXTURES_DIR.glob(f"{args.slice}_*.json"))
        require(bool(files), "no HTTP/SSE fixtures")
        for path in files:
            context = path.name
            spec = parse_json(path.read_bytes())
            require(
                isinstance(spec, dict) and spec.get("slice") == args.slice,
                "missing or mismatched slice",
            )
            cases = spec.get("cases")
            require(isinstance(cases, list) and bool(cases), "expected nonempty cases list")
            names = set()
            for index, case in enumerate(cases):
                context = f"{path.name}::cases[{index}]"
                require(isinstance(case, dict), "case must be an object")
                name = case.get("name")
                require(
                    isinstance(name, str) and bool(name.strip()) and name not in names,
                    "missing or duplicate name",
                )
                names.add(name)
                context = f"{path.name}::{name}"
                run_case(args.target, case, record)
                total += 1
                print(f"[{args.mode}] {context} OK")
            if record:
                pending[path] = json.dumps(spec, indent=2, ensure_ascii=False, allow_nan=False) + "\n"
        for path, content in pending.items():
            path.write_text(content, encoding="utf-8")
    except (ValueError, OSError, http.client.HTTPException) as exc:
        print(f"[FAIL] {context}: {exc}", file=sys.stderr)
        return 1
    print(f"[golden] {args.mode} succeeded for {total} cases for {args.slice}.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
