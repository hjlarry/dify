"""Exercise the pinned Upstash SDK and Go adapter against a disposable REST fixture."""

import json
import os
import re
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread

TOKEN = "local-upstash"
ORIGINAL = "be1e2578-8f6c-432e-a173-cb23ad673c49"
NODE = "064a1d74-d288-403c-8318-002f58980fe8"


class Index(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def select(self, pattern):
        rows = list(self.server.rows.values())
        clauses = pattern.split(" AND ") if pattern else []
        for clause in clauses:
            if clause == "HAS NOT FIELD dify_stable_id":
                rows = [x for x in rows if "dify_stable_id" not in x["metadata"]]
            elif match := re.fullmatch(r"dataset_id = '([\w-]+)'", clause):
                rows = [x for x in rows if x["metadata"]["dataset_id"] == match[1]]
            elif match := re.fullmatch(
                r"(document_id|doc_id) IN \(([^()]+)\)", clause, re.IGNORECASE
            ):
                ids = {s.strip(" '") for s in match[2].split(",")}
                rows = [x for x in rows if x["metadata"][match[1]] in ids]
            else:
                raise AssertionError(clause)
        return rows

    def do_POST(self):
        assert self.headers["Authorization"] == "Bearer " + TOKEN
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        rows = self.server.rows
        if self.path == "/upsert":
            for item in body:
                assert len(item["vector"]) == 2 and item["metadata"]["doc_id"]
                rows[item["id"]] = item
            result = "Success"
        elif self.path == "/query":
            assert body["includeMetadata"] and body["includeData"]
            hits = self.select(body["filter"])
            result = sorted(
                [
                    dict(
                        item,
                        score=sum(
                            a * b
                            for a, b in zip(item["vector"], body["vector"], strict=True)
                        ),
                    )
                    for item in hits
                ],
                key=lambda x: -x["score"],
            )[: body["topK"]]
        elif self.path == "/range":
            assert body["includeMetadata"]
            start = int(body["cursor"])
            end = start + body["limit"]
            result = {
                "nextCursor": str(end) if end < len(rows) else "",
                "vectors": [
                    {"id": x["id"], "metadata": x["metadata"]}
                    for x in list(rows.values())[start:end]
                ],
            }
        elif self.path == "/delete":
            if "ids" in body:
                ids = body["ids"]
            else:
                assert (
                    body["filter"].startswith("dataset_id = ")
                    and " AND doc_id IN " in body["filter"]
                )
                ids = [x["id"] for x in self.select(body["filter"])]
            result = {"deleted": sum(rows.pop(i, None) is not None for i in ids)}
        else:
            raise AssertionError(self.path)
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps({"result": result}).encode())


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_upstash.upstash_vector import UpstashVector, UpstashVectorConfig

    with ThreadingHTTPServer(("127.0.0.1", 0), Index) as server:
        server.rows = {}
        url = "http://127.0.0.1:" + str(server.server_port)
        driver = UpstashVector(
            "legacycollection", UpstashVectorConfig(url=url, token=TOKEN)
        )
        thread = Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            driver.create(
                [
                    Document(
                        page_content="old format",
                        metadata={
                            "doc_id": NODE,
                            "document_id": ORIGINAL,
                            "dataset_id": ORIGINAL,
                        },
                    )
                ],
                [[1.0, 0.0]],
            )
            assert len(server.rows) == 1
            subprocess.run(
                [
                    "go",
                    "test",
                    "-v",
                    "-race",
                    "-count=1",
                    "-run",
                    "^TestStoredUpstash$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                env={**os.environ, "VDB_TEST_HTTP": url, "VDB_TEST_KEY": TOKEN},
                check=True,
            )
            found = driver.search_by_vector(
                [1.0, 0.0], top_k=3, document_ids_filter=[ORIGINAL]
            )
            assert (
                len(server.rows) == len(found) == 1
                and found[0].page_content == "Dify workflow"
            )
            assert (
                found[0].metadata["doc_id"] == NODE
                and found[0].metadata["dataset_id"] == ORIGINAL
            )
        finally:
            server.shutdown()
            thread.join()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
