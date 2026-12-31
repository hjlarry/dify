"""VikingDB v1 compatibility using the 1.21.1 driver and Volcengine signing SDK."""

import json
import os
import subprocess
import sys
from datetime import datetime
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from types import SimpleNamespace
from unittest.mock import MagicMock, patch
from urllib.parse import parse_qsl, urlsplit

from volcengine.auth.SignerV4 import SignerV4
from volcengine.Credentials import Credentials
from volcengine.viking_db import DistanceType, IndexType, QuantType

ORIGINAL = "be1e2578-8f6c-432e-a173-cb23ad673c49"
NODE = "064a1d74-d288-403c-8318-002f58980fe8"


class Viking(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, data=None, code=0):
        raw = json.dumps(
            {
                "code": code,
                "message": "missing" if code else "success",
                "request_id": "000001",
                "data": data,
            }
        ).encode()
        self.send_response(400 if code else 200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        uri = urlsplit(self.path)
        params = dict(parse_qsl(uri.query))
        body = self.rfile.read(int(self.headers.get("Content-Length", 0))).decode()
        signing = SimpleNamespace(
            host=self.headers["Host"],
            method=self.command,
            path=uri.path,
            body=body,
            query=params,
            header_list={
                "Content-Type": self.headers["Content-Type"],
                "Host": self.headers["Host"],
            },
            date=datetime.strptime(self.headers["X-Date"], "%Y%m%dT%H%M%SZ"),
            is_sign_url=False,
        )
        expected = SignerV4.sign_only(
            signing, Credentials("local", "test-only", "air", "cn-shanghai")
        )
        assert self.headers["X-Content-Sha256"] == expected.xContextSha256
        assert self.headers["Authorization"] == expected.authorization, (
            uri.path,
            expected.authorization.split("Signature=")[0],
            self.headers["Authorization"].split("Signature=")[0],
        )
        path = uri.path
        if path == "/api/viking_db/data/ping":
            return self.reply()
        data = json.loads(body) if body else params
        name = data["collection_name"]
        assert name == name.lower()
        s = self.server
        if path == "/api/collection/create":
            assert name not in s.collections
            if s.collections:
                assert data["fields"] == s.collections["legacycollection"]["fields"]
            s.collections[name] = data
            s.rows[name] = {}
            return self.reply()
        if name not in s.collections:
            return self.reply(code=1000005)
        rows = s.rows[name]
        if path == "/api/collection/info":
            return self.reply(s.collections[name])
        if path.startswith("/api/index/"):
            assert data["index_name"] == name + "_idx"
        if path == "/api/index/create":
            assert name not in s.indexes and data["partition_by"] == "group_id"
            if s.indexes:
                assert (
                    data["vector_index"]
                    == s.indexes["legacycollection"]["vector_index"]
                )
            s.indexes[name] = data
            return self.reply()
        if path == "/api/index/info":
            if name not in s.indexes:
                return self.reply(code=1000008)
            return self.reply(s.indexes[name])
        if path == "/api/collection/upsert_data":
            assert data["ttl"] is None
            for record in data["fields"]:
                meta = json.loads(record["metadata"])
                assert (
                    record["group_id"] == meta["dataset_id"]
                    and record["id"] == meta["doc_id"]
                )
                rows[record["id"]] = record
            return self.reply()
        if path == "/api/collection/fetch_data":
            assert self.command == "GET" and 0 < len(data["primary_keys"]) <= 100
            return self.reply(
                [
                    rows.get(key, {"id": key, "message": "no data found"})
                    for key in data["primary_keys"]
                ]
            )
        if path == "/api/collection/del_data":
            for key in data["primary_keys"]:
                del rows[key]
            return self.reply()
        assert path == "/api/index/search" and self.command == "POST"
        q = data["search"]
        assert q["partition"] == "default"
        if "order_by_vector" in q:
            vector = q["order_by_vector"]["vectors"][0]
        else:
            assert q["filter"]["op"] == "must" and q["filter"]["field"] == "group_id"
            vector = None
        excluded = set(q.get("primary_key_not_in", []))
        found = []
        for key, row in rows.items():
            if (
                key in excluded
                or "filter" in q
                and row["group_id"] not in q["filter"]["conds"]
            ):
                continue
            score = (
                sum(x * y for x, y in zip(vector, row["vector"], strict=True))
                if vector
                else 0
            )
            fields = {k: row[k] for k in q.get("output_fields", row)}
            found.append({"id": key, "fields": fields, "score": score})
        return self.reply([sorted(found, key=lambda r: -r["score"])[: q["limit"]]])

    do_POST = do_GET


def serve():
    s = ThreadingHTTPServer(("127.0.0.1", 0), Viking)
    s.collections = {}
    s.rows = {}
    s.indexes = {}
    Thread(target=s.serve_forever, daemon=True).start()
    return s


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_vikingdb import vikingdb_vector as legacy

    with serve() as s, patch.object(legacy, "redis_client", MagicMock()) as cache:
        cache.get.return_value = None
        host = f"127.0.0.1:{s.server_port}"
        cfg = legacy.VikingDBConfig(
            host=host,
            scheme="http",
            access_key="local",
            secret_key="test-only",
            region="cn-shanghai",
            connection_timeout=5,
            socket_timeout=5,
        )
        try:
            v = legacy.VikingDBVector("legacycollection", ORIGINAL, cfg)
            docs = [
                Document(
                    page_content="old format",
                    metadata={
                        "doc_id": NODE,
                        "dataset_id": ORIGINAL,
                        "document_id": ORIGINAL,
                    },
                )
            ]
            try:
                v.create(docs, [[1.0, 0.0]])
            except AttributeError as err:
                # The pinned driver passes strings to SDK parameters whose
                # serializer uses Enum.value. Supply the intended enums only.
                assert "'str' object has no attribute 'value'" in str(err)
                assert "legacycollection" in s.collections and not s.indexes
                cfg.index_type = IndexType.HNSW
                cfg.quant = QuantType.Float
                cfg.distance = DistanceType.L2
                v.create(docs, [[1.0, 0.0]])
            subprocess.run(
                [
                    "go",
                    "test",
                    "-v",
                    "-race",
                    "-count=1",
                    "-run",
                    "^TestStoredVikingDB$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                env={**os.environ, "VDB_TEST_HTTP": "http://" + host},
                check=True,
            )
            hits = v.search_by_vector(
                [1.0, 0.0], top_k=2, document_ids_filter=[ORIGINAL]
            )
            assert (
                len(hits) == 1
                and hits[0].page_content == "Dify workflow"
                and hits[0].metadata["doc_id"] == NODE
            )
        finally:
            s.shutdown()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
