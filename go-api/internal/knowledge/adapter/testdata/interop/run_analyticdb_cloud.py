"""Exercise both signed AnalyticDB OpenAPI clients against a loopback protocol fixture."""

import json
import os
import re
import subprocess
import sys
from contextlib import nullcontext
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from unittest.mock import MagicMock, patch
from urllib.parse import parse_qs, urlsplit
from uuid import uuid4


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def reply(self, data, code=200):
        encoded = json.dumps(data).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(encoded)))
        self.end_headers()
        self.wfile.write(encoded)

    def do_POST(self):
        params = parse_qs(urlsplit(self.path).query)
        params.update(
            parse_qs(
                self.rfile.read(int(self.headers.get("Content-Length", "0"))).decode()
            )
        )
        p = {key: value[0] for key, value in params.items()}
        action = self.headers["x-acs-action"]
        assert (
            self.headers["authorization"]
            and self.headers["x-acs-version"] == "2016-05-03"
        )
        assert p["RegionId"] == "cn-hangzhou" and p["DBInstanceId"] == "gp-local"
        table = p.get("Collection")
        tables = self.server.tables
        if action == "InitVectorDatabase":
            assert p["ManagerAccount"] == "test"
        elif action == "DescribeNamespace":
            assert p["Namespace"] == "dify"
        elif action == "CreateCollection":
            assert (
                p["FullTextRetrievalFields"] == "page_content"
                and p["Metrics"] == "cosine"
            )
            assert json.loads(p["Metadata"]) == {
                "ref_doc_id": "text",
                "page_content": "text",
                "metadata_": "jsonb",
            }
            assert int(p["Dimension"]) == 2
            tables[table] = {}
        elif table not in tables:
            return self.reply(
                {"Code": "NotFound", "Message": "No collection", "RequestId": "test"},
                404,
            )
        elif action == "DescribeCollection":
            assert p["NamespacePassword"] == "local-ns"
        elif action == "UpsertCollectionData":
            for row in json.loads(p["Rows"]):
                key = row.get("Id") or str(uuid4())
                m = row["Metadata"]
                assert json.loads(m["metadata_"])["doc_id"] == m["ref_doc_id"]
                tables[table][key] = {
                    "Id": key,
                    "Metadata": m,
                    "Values": {"value": row["Vector"]},
                }
        elif action == "DeleteCollectionData":
            for key, row in list(tables[table].items()):
                if self.matches(row, p["CollectionDataFilter"]):
                    del tables[table][key]
        elif action == "QueryCollectionData":
            found = []
            for row in tables[table].values():
                if not self.matches(row, p.get("Filter", "")):
                    continue
                if "Vector" in p:
                    vec = json.loads(p["Vector"])
                    score = sum(
                        a * b for a, b in zip(row["Values"]["value"], vec, strict=True)
                    )
                elif "Content" in p:
                    words = p["Content"].lower().split()
                    if not any(
                        w in row["Metadata"]["page_content"].lower() for w in words
                    ):
                        continue
                    score = 1.0
                else:
                    assert p["OrderBy"] == "id ASC"
                    score = 0.0
                found.append(dict(row, Score=score))
            found.sort(key=lambda row: (-row["Score"], row["Id"]))
            start, limit = int(p.get("Offset", 0)), int(p["TopK"])
            if start:
                self.server.paged = True
            return self.reply(
                {
                    "Status": "success",
                    "Total": len(found),
                    "Matches": {"match": found[start : start + limit]},
                }
            )
        else:
            raise AssertionError(action)
        self.reply({"Status": "success"})

    @staticmethod
    def matches(row, expr):
        meta = row["Metadata"]
        fields = {"id": row["Id"], "ref_doc_id": meta["ref_doc_id"]}
        for key in ("dataset_id", "document_id"):
            fields["metadata_->>'" + key + "'"] = json.loads(meta["metadata_"])[key]
        if not expr:
            return True
        for condition in expr.split(" AND "):
            if " IN " in condition:
                field, choices = condition.split(" IN ")
                if fields[field] not in re.findall("'([^']*)'", choices):
                    return False
            else:
                field, value = condition.split("=")
                if fields[field.strip()] != value.strip(" '"):
                    return False
        return True


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_analyticdb import analyticdb_vector_openapi as legacy

    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    doc = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )
    with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server:
        server.tables = {"legacycollection": {}}
        server.paged = False
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        endpoint = f"127.0.0.1:{server.server_port}"
        cfg = legacy.AnalyticdbVectorOpenAPIConfig(
            region_id="cn-hangzhou",
            instance_id="gp-local",
            namespace="dify",
            account="test",
            account_password="test-only",
            namespace_password="local-ns",
            access_key_id="local",
            access_key_secret="local-only",
        )
        params = cfg.to_analyticdb_client_params()
        params.update(endpoint=endpoint, protocol="HTTP")
        try:
            with (
                patch.object(legacy, "redis_client", MagicMock()) as cache,
                patch.object(
                    type(cfg), "to_analyticdb_client_params", return_value=params
                ),
            ):
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                writer = legacy.AnalyticdbVectorOpenAPI("LegacyCollection", cfg)
                writer.add_texts([doc], [[1.0, 0.0]])
                before = set(server.tables["legacycollection"])
                assert len(before) == 1
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredAnalyticCloud$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    check=True,
                    env={**os.environ, "VDB_TEST_HTTP": "http://" + endpoint},
                )
                assert set(server.tables["legacycollection"]) == before and server.paged
                for table in ("LegacyCollection", "NewCollection"):
                    reader = legacy.AnalyticdbVectorOpenAPI(table, cfg)
                    for hits in (
                        reader.search_by_vector(
                            [1.0, 0.0], top_k=4, document_ids_filter=[original]
                        ),
                        reader.search_by_full_text(
                            "Dify", top_k=4, document_ids_filter=[original]
                        ),
                    ):
                        assert (
                            len(hits) == 1
                            and hits[0].metadata["doc_id"] == node
                            and hits[0].page_content == "Dify workflow"
                        )
        finally:
            server.shutdown()
            thread.join()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
