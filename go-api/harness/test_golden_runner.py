"""Exercise golden fixtures over a loopback HTTP connection, without external services."""

from __future__ import annotations

import io
import json
import tempfile
import threading
import unittest
from contextlib import redirect_stderr, redirect_stdout
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from unittest.mock import patch

if __package__:
    from . import golden_runner
else:
    import golden_runner


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        self.server.request_json = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.do_GET()

    def do_GET(self):
        status, mime, data = self.server.reply
        self.send_response(status)
        self.send_header("Content-Type", mime)
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *args):
        pass


CASE = {
    "name": "health",
    "path": "/health",
    "expect_status": 200,
    "expect_body": {"status": "ok"},
}
START = {
    "event": "workflow_started",
    "task_id": "recorded",
    "data": {"created_at": 123},
}
END = {"event": "workflow_finished", "task_id": "recorded", "data": {"ok": True}}
SSE = {
    "name": "workflow",
    "path": "/stream",
    "sse": True,
    "expect_status": 200,
    "expect_events": [START, END],
    "ignore_fields": ["task_id", "created_at"],
}
STREAM_MIME = "text/event-stream; charset=utf-8"


def frame(payload):
    return b"data: " + json.dumps(payload).encode() + b"\n\n"


class RunnerTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), Handler)
        cls.target = f"http://127.0.0.1:{cls.server.server_port}"
        thread = threading.Thread(target=cls.server.serve_forever, args=(0.02,), daemon=True)
        thread.start()
        cls.addClassCleanup(cls.server.server_close)
        cls.addClassCleanup(thread.join)
        cls.addClassCleanup(cls.server.shutdown)

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.fixture = Path(temp.name) / "S00_example.json"
        self.server.reply = (200, "application/json", b'{"status":"ok"}')

    def check(self, *cases, mode="verify", passes=True):
        if cases:
            self.fixture.write_text(json.dumps({"slice": "S00", "cases": cases}), encoding="utf-8")
        output = io.StringIO()
        with (
            patch.object(golden_runner, "FIXTURES_DIR", self.fixture.parent),
            redirect_stdout(output),
            redirect_stderr(output),
        ):
            code = golden_runner.main(["--target", self.target, "--slice", "S00", "--mode", mode])
        self.assertEqual(code, 0 if passes else 1, output.getvalue())

    def test_no_empty_malformed_or_mismatched_fixture_can_pass(self):
        self.check(passes=False)
        for raw in (
            "{",
            "[]",
            '{"slice":"S00"}',
            '{"slice":"S00","cases":[]}',
            '{"slice":"S01","cases":[{}]}',
        ):
            with self.subTest(raw=raw):
                self.fixture.write_text(raw, encoding="utf-8")
                self.check(passes=False)

    def test_invalid_or_incomplete_case_fails(self):
        for key in ("name", "path", "expect_status", "expect_body"):
            self.check({k: v for k, v in CASE.items() if k != key}, passes=False)
        for update in (
            {"path": "health"},
            {"sse": "false"},
            {"ignore_fields": "status"},
            {"expect_headers": []},
            {"expect_header": {"missing": "expected"}},
            {"headers": {"bad key": "value"}},
            {"expect_events": []},
            {"expect_status": "200"},
        ):
            self.check({**CASE, **update}, passes=False)
        self.check(CASE, CASE, passes=False)
        self.check(CASE, None, passes=False)

    def test_http_status_json_and_selected_headers(self):
        self.check({**CASE, "expect_headers": {"cache-Control": "no-cache"}})
        self.check({**CASE, "expect_headers": {"cache-control": "private"}}, passes=False)
        self.check({**CASE, "expect_headers": {"missing": "value"}}, passes=False)
        self.server.reply = (403, "application/json; charset=UTF-8", b'{"status":"ok"}')
        self.check(CASE, passes=False)
        self.check({**CASE, "expect_status": 403})
        self.server.reply = (200, "text/plain", b'{"status":"ok"}')
        self.check(CASE, passes=False)

    def test_canonical_json_compares_final_bytes(self):
        case = {**CASE, "canonical_json": True}
        self.check(case)
        self.server.reply = (200, "application/json", b'{"status":"ok"}\n')
        self.check(case, passes=False)
        self.check(CASE)

    def test_record_and_verify_json_post(self):
        self.server.reply = (
            400,
            "application/json",
            b'{"code":"invalid","request_id":"recorded"}',
        )
        self.check(
            {
                "name": "post",
                "path": "/run",
                "method": "POST",
                "body": {"input": "你好"},
                "ignore_fields": ["request_id"],
                "expect_headers": {"Cache-Control": ""},
            },
            mode="record",
        )
        self.assertEqual(self.server.request_json, {"input": "你好"})
        case = json.loads(self.fixture.read_text(encoding="utf-8"))["cases"][0]
        self.assertEqual(case["expect_headers"], {"Cache-Control": "no-cache"})
        self.assertEqual(case["expect_status"], 400)
        self.server.reply = (
            400,
            "application/json",
            b'{"code":"invalid","request_id":"new"}',
        )
        self.check()
        self.server.reply = (400, "application/json", b'{"code":"invalid"}')
        self.check(passes=False)

    def test_http_json_must_be_valid_and_type_exact(self):
        for raw in (
            b'{"status":"ok","extra":true}',
            b'{"status":"bad","status":"ok"}',
            b'{"status": NaN}',
            b'{"status":"\xff"}',
            b"ok",
            b"",
        ):
            with self.subTest(raw=raw):
                self.server.reply = (200, "application/json", raw)
                self.check(CASE, passes=False)
        self.server.reply = (200, "application/json", b'{"items":[{"flag":1}]}')
        self.check({**CASE, "expect_body": {"items": [{"flag": True}]}}, passes=False)

    def test_sse_requires_full_payloads_in_order_and_valid_heartbeats(self):
        self.server.reply = (
            200,
            STREAM_MIME,
            frame(START) + b"event: ping\n\n" + frame(END),
        )
        self.check(SSE)
        self.check({k: v for k, v in SSE.items() if k != "expect_events"}, passes=False)
        for events in (
            [],
            ["workflow_started", "workflow_finished"],
            [{"event": START["event"]}, END],
        ):
            self.check({**SSE, "expect_events": events}, passes=False)
        self.check({**SSE, "ignore_fields": ["event"]}, passes=False)
        self.check({**SSE, "ignore_fields": ["data"]}, passes=False)
        self.server.reply = (200, "application/json", frame(START) + frame(END))
        self.check(SSE, passes=False)
        for stream in (
            frame(END) + frame(START),
            frame(START) + frame({**END, "data": {"ok": 1}}),
            frame(START),
            frame(START) + frame(END) + frame(END),
            b"event: ping\n\n",
            frame(START) + frame(END)[:-1],
        ):
            with self.subTest(stream=stream):
                self.server.reply = (200, STREAM_MIME, stream)
                self.check(SSE, passes=False)

    def test_sse_rejects_unrecognized_and_malformed_frames_even_while_recording(self):
        for bad in (
            b"\n",
            b": ignored\n\n",
            b"event: bad\n\n",
            b"data: {}\n\n",
            b"data: {\n\n",
            b"data: []\n\n",
            b"data: \xff\n\n",
            b'data: {"event":"message"}\n\n',
        ):
            with self.subTest(bad=bad):
                self.server.reply = (200, STREAM_MIME, frame(START) + bad + frame(END))
                self.check(SSE, passes=False)
                self.check(SSE, mode="record", passes=False)

    def test_record_then_verify_masks_only_dynamic_scalar_values(self):
        self.server.reply = (200, STREAM_MIME, frame(START) + frame(END))
        self.check({k: v for k, v in SSE.items() if not k.startswith("expect_")}, mode="record")
        events = json.loads(self.fixture.read_text(encoding="utf-8"))["cases"][0]["expect_events"]
        self.assertEqual(events[1]["data"], {"ok": True})
        self.assertNotEqual(events[0]["task_id"], START["task_id"])
        fresh = {**START, "task_id": "live", "data": {"created_at": 456}}
        end = {**END, "task_id": "live"}
        self.server.reply = (200, STREAM_MIME, frame(fresh) + frame(end))
        self.check()
        for update in ({"task_id": 1}, {"data": {}}, {"data": {"created_at": "456"}}):
            self.server.reply = (
                200,
                STREAM_MIME,
                frame({**fresh, **update}) + frame(end),
            )
            self.check(passes=False)


if __name__ == "__main__":
    unittest.main()
