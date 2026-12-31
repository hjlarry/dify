"""Run the two Volume drivers against loopback SQL, Arrow and file endpoints."""

import base64
import json
import os
import re
import socket
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from unittest.mock import patch

import pyarrow as pa


def result(names, rows):
    fields = [
        {
            "name": name,
            "type": {
                "category": {"size": "INT64", "distance": "FLOAT64"}.get(
                    name, "STRING"
                ),
                "nullable": True,
            },
        }
        for name in names
    ]
    arrays = [
        pa.array(
            [row[i] for row in rows],
            type={"size": pa.int64(), "distance": pa.float64()}.get(name, pa.string()),
        )
        for i, name in enumerate(names)
    ]
    table = pa.Table.from_arrays(arrays, names=names)
    out = pa.BufferOutputStream()
    with pa.ipc.new_stream(out, table.schema) as writer:
        writer.write_table(table)
    encoded = base64.b64encode(out.getvalue().to_pybytes()).decode()
    return {
        "status": {"state": "SUCCEED"},
        "resultSet": {"metadata": {"fields": fields}, "data": {"data": [encoded]}},
    }


def field(value):
    return result(["result"], [(value,)])


class Service(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, obj):
        raw = obj if isinstance(obj, bytes) else json.dumps(obj).encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(raw)))
        self.send_header(
            "Content-Type",
            "application/octet-stream"
            if isinstance(obj, bytes)
            else "application/json",
        )
        self.end_headers()
        self.wfile.write(raw)

    def do_PUT(self):
        target = self.server.targets[self.path]
        self.server.objects[target] = self.rfile.read(
            int(self.headers["Content-Length"])
        )
        self.reply(b"")

    def do_GET(self):
        self.reply(self.server.objects[self.server.targets[self.path]])

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/clickzetta-portal/user/loginSingle":
            return self.reply({"code": 0, "data": {"token": "fixture"}})
        if self.path != "/lh/submitJob":
            print("unexpected call", self.path, flush=True)
            self.send_error(404)
            return
        q = request["jobDesc"]["sqlJob"]["query"]
        sql = (q[0] if isinstance(q, list) else q["0"]).strip().rstrip(";")
        cmd = sql.split()[0].upper()
        volume = self.server.volume
        if cmd in {"PUT", "GET", "LIST", "REMOVE"}:
            assert volume in sql, sql
        args = re.findall("'([^']*)'", sql)
        if cmd in ("PUT", "GET"):
            local, key = args if cmd == "PUT" else reversed(args)
            path = "/transfer/" + str(len(self.server.targets))
            self.server.targets[path] = key
            ticket = {"presignedUrls": [self.server.origin + path], "paths": [key]}
            outcome = {
                "status": "SUCCESS",
                "request": {
                    "command": cmd,
                    "localPaths": [local],
                    "volumeIdentifier": volume,
                    "file": key,
                },
                "ticket": ticket,
            }
            self.reply(field(json.dumps(outcome)))
        elif cmd == "LIST":
            data = self.server.objects
            self.reply(
                result(
                    ["relative_path", "url", "size", "last_modified_time"],
                    [(k, "", len(v), "2026-06-01") for k, v in data.items()],
                )
            )
        elif cmd == "REMOVE":
            del self.server.objects[args[0]]
            self.reply(field("ok"))
        elif cmd == "SHOW":
            self.reply(result(["table"], [("dataset_ops_trace",)]))
        elif cmd == "CREATE":
            self.reply(field("ok"))
        else:
            print("unexpected query", cmd, flush=True)
            self.send_error(400)


def verify(api: Path, kind: str):
    sys.path.insert(0, str(api.resolve()))
    os.environ.update(no_proxy="*", NO_PROXY="*")
    resolve = socket.getaddrinfo

    def local(host, *args, **kw):
        if host != "127.0.0.1":
            raise ValueError("only the loopback driver fixture is allowed")
        return resolve(host, *args, **kw)

    with (
        ThreadingHTTPServer(("127.0.0.1", 0), Service) as server,
        patch.object(socket, "getaddrinfo", local),
    ):
        origin = f"http://127.0.0.1:{server.server_port}"
        server.origin = origin
        server.objects = {}
        server.targets = {}
        server.volume = {
            "external": "VOLUME sample",
            "dataset": "TABLE VOLUME dataset_ops_trace",
        }.get(kind, "USER VOLUME")
        Thread(target=server.serve_forever, daemon=True).start()
        os.environ.update(
            STORAGE_TYPE="clickzetta-volume",
            CLICKZETTA_VOLUME_TYPE="table" if kind == "dataset" else kind,
            CLICKZETTA_TEST_MODE=kind,
            CLICKZETTA_VOLUME_NAME="sample",
            CLICKZETTA_VOLUME_USERNAME="local",
            CLICKZETTA_VOLUME_PASSWORD="test-only",
            CLICKZETTA_VOLUME_INSTANCE="local",
            CLICKZETTA_VOLUME_SERVICE=origin,
            CLICKZETTA_VOLUME_WORKSPACE="demo",
            CLICKZETTA_VOLUME_VCLUSTER="dev",
            CLICKZETTA_VOLUME_SCHEMA="dify",
            CLICKZETTA_VOLUME_DIFY_PREFIX="dify_km",
        )
        from extensions.storage.clickzetta_volume import (
            clickzetta_volume_storage as legacy,
        )

        connect = legacy.clickzetta.connect

        def loopback(**kw):
            assert kw["service"] == origin
            return connect(**kw, protocol="http")

        with patch.object(legacy.clickzetta, "connect", loopback):
            source = legacy.ClickZettaVolumeStorage(legacy.ClickZettaVolumeConfig())
            key = (
                "ops_trace/tenant/reference.txt"
                if kind == "dataset"
                else "upload_files/tenant/reference.txt"
            )
            source.save(key, b"from python")
            path = {
                "user": "dify_km/" + key,
                "table": "dify_km/tenant/reference.txt",
                "dataset": "tenant/reference.txt",
                "external": key,
            }[kind]
            assert server.objects == {path: b"from python"}
            subprocess.run(
                [
                    "go",
                    "test",
                    "-tags",
                    "storageinterop",
                    "-race",
                    "-count=1",
                    "-v",
                    "-run",
                    "^TestClickZettaStorageInterop$",
                    "./internal/platform/blob",
                ],
                check=True,
            )
            assert source.load_once(key) == b"from go"
            assert server.objects == {path: b"from go"}
            print("ClickZetta", kind, "round trip passed")
        server.shutdown()


if __name__ == "__main__":
    verify(Path(sys.argv[1]), sys.argv[2])
