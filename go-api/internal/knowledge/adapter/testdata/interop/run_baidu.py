"""Check 1.21.1 pymochow and Go against the same loopback Mochow API."""

import json
import os
import re
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from unittest.mock import MagicMock, patch

ORIGINAL = "be1e2578-8f6c-432e-a173-cb23ad673c49"
NODE = "064a1d74-d288-403c-8318-002f58980fe8"


def match(row, expr):
    for clause in expr.split(" AND "):
        if test := re.fullmatch(r'metadata\["dataset_id"\] = "([\w-]+)"', clause):
            if row["metadata"]["dataset_id"] != test[1]:
                return False
        elif test := re.fullmatch(
            r"""(id|metadata\["document_id"\]) IN\((.+)\)""", clause
        ):
            value = row["id"] if test[1] == "id" else row["metadata"]["document_id"]
            if value not in re.findall(r"'([\w-]+)'", test[2]):
                return False
        else:
            raise AssertionError(clause)
    return True


class Mochow(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, code=0, **payload):
        raw = json.dumps(
            {"code": code, "msg": "Missing" if code else "OK", **payload}
        ).encode()
        self.send_response(400 if code else 200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_DELETE(self):
        # Only 1.21.1 issues a drop for a missing table.
        assert not self.server.tables
        self.reply(69)

    def do_POST(self):
        assert self.headers["Authorization"] == "Bearer account=test&api_key=test-only"
        data = json.loads(
            self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}"
        )
        path = self.path.rstrip("=")
        s = self.server
        if path == "/v1/database?list":
            return self.reply(databases=s.databases)
        assert data["database"] == "test"
        if path == "/v1/database?create":
            assert not s.databases
            s.databases.append("test")
            return self.reply()
        if path == "/v1/table?list":
            return self.reply(tables=list(s.tables))
        name = data["table"]
        assert name == name.lower()
        if path == "/v1/table?create":
            assert name not in s.tables
            if s.tables:
                legacy = s.tables["legacycollection"]
                for field in [
                    "schema",
                    "replication",
                    "enableDynamicField",
                    "description",
                    "partition",
                ]:
                    assert data[field] == legacy[field], (
                        field,
                        data[field],
                        legacy[field],
                    )
            s.tables[name] = data
            s.points[name] = {}
            return self.reply()
        if name not in s.tables:
            return self.reply(69)
        schema = s.tables[name]
        indexes = [{**i, "state": "NORMAL"} for i in schema["schema"]["indexes"]]
        if path == "/v1/table?desc":
            return self.reply(
                table={
                    **schema,
                    "state": "NORMAL",
                    "createTime": 10,
                    "aliases": [],
                    "schema": {**schema["schema"], "indexes": indexes},
                }
            )
        if path == "/v1/index?rebuild":
            assert data["indexName"] == "vector_idx"
            s.built.add(name)
            return self.reply()
        if path == "/v1/index?desc":
            assert name in s.built and data["indexName"] == "vector_idx"
            return self.reply(index=indexes[0])
        rows = s.points[name]
        if path == "/v1/row?upsert":
            for row in data["rows"]:
                assert row["id"] == row["metadata"]["doc_id"]
                assert len(row["vector"]) == schema["schema"]["fields"][3]["dimension"]
                rows[row["id"]] = row
            return self.reply(affectedCount=len(data["rows"]))
        if path == "/v1/row?delete":
            assert 'metadata["dataset_id"]' in data["filter"]
            for key, row in list(rows.items()):
                if match(row, data["filter"]):
                    del rows[key]
            return self.reply()
        if path == "/v1/row?select":
            assert data["readConsistency"] == "STRONG"
            marker = data.get("marker", {}).get("id", "")
            ids = [
                key
                for key in sorted(rows)
                if key > marker and match(rows[key], data["filter"])
            ]
            page = ids[: data["limit"]]
            more = len(page) < len(ids)
            return self.reply(
                rows=[{k: rows[key][k] for k in data["projections"]} for key in page],
                isTruncated=more,
                nextMarker={"id": page[-1]} if more else {},
            )
        assert path == "/v1/row?search"
        assert data["readConsistency"] == "EVENTUAL"
        if "anns" in data:
            params = data["anns"]
            assert params["vectorField"] == "vector" and params["params"]["ef"] == 20
            limit = params["params"]["limit"]
            vector = params["vectorFloats"]
        else:
            params = data
            assert data["BM25SearchParams"]["indexName"] == "content_inverted_idx"
            limit = data["limit"]
            vector = None
        hits = []
        for row in rows.values():
            if not match(row, params["filter"]):
                continue
            if vector:
                score = sum(x * y for x, y in zip(row["vector"], vector, strict=True))
            else:
                score = sum(
                    word in row["page_content"]
                    for word in data["BM25SearchParams"]["searchText"].split()
                )
                if not score:
                    continue
            hits.append(
                {
                    "score": score,
                    "distance": 0.03,
                    "row": {k: row[k] for k in data["projections"]},
                }
            )
        return self.reply(rows=sorted(hits, key=lambda x: -x["score"])[:limit])


def serve():
    s = ThreadingHTTPServer(("127.0.0.1", 0), Mochow)
    s.databases = []
    s.tables = {}
    s.points = {}
    s.built = set()
    Thread(target=s.serve_forever, daemon=True).start()
    return s


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_baidu import baidu_vector as legacy

    with serve() as s, patch.object(legacy, "redis_client", MagicMock()) as cache:
        cache.get.return_value = None
        url = f"http://127.0.0.1:{s.server_port}"
        try:
            v = legacy.BaiduVector(
                "legacycollection",
                legacy.BaiduConfig(
                    endpoint=url, account="test", api_key="test-only", database="test"
                ),
            )
            v.create(
                [
                    Document(
                        page_content="old format",
                        metadata={
                            "doc_id": NODE,
                            "dataset_id": ORIGINAL,
                            "document_id": ORIGINAL,
                        },
                    )
                ],
                [[1.0, 0.0]],
            )
            subprocess.run(
                [
                    "go",
                    "test",
                    "-v",
                    "-race",
                    "-count=1",
                    "-run",
                    "^TestStoredBaidu$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                env={**os.environ, "VDB_TEST_HTTP": url},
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
            hits = v.search_by_full_text(
                "Dify", top_k=2, document_ids_filter=[ORIGINAL]
            )
            assert len(hits) == 1 and hits[0].metadata["doc_hash"] == "hash"
        finally:
            s.shutdown()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
