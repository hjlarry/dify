"""Run the original and Go drivers against a loopback SQL/Arrow test service."""

import json
import math
import os
import re
import socket
import sqlite3
import subprocess
import sys
from http.server import ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[4] / "platform/blob/testdata"))
from run_clickzetta import Service, field, result


def distance(a, b):
    x, y = json.loads(a), json.loads(b)
    return 1 - sum(i * j for i, j in zip(x, y, strict=True)) / math.hypot(
        *x
    ) / math.hypot(*y)


class VectorSQL(Service):
    def do_POST(self):
        if self.path == "/clickzetta-portal/user/loginSingle":
            return super().do_POST()
        assert self.path == "/lh/submitJob"
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        queries = request["jobDesc"]["sqlJob"]["query"]
        sql = (
            (queries[0] if isinstance(queries, list) else queries["0"])
            .strip()
            .rstrip(";")
            .strip()
        )
        try:
            return self.reply(self.run_statement(sql))
        except (sqlite3.Error, AssertionError, TypeError, ValueError, IndexError):
            self.server.failures.append(sql[:255])
            self.reply(
                {"status": {"state": "FAILED", "message": "unsupported fixture query"}}
            )

    def run_statement(self, sql):
        db = self.server.db
        cmd = sql.split()[0].upper()
        if cmd == "SET" or sql == "SELECT 1":
            return field("1")
        if cmd == "SHOW":
            return result(["index"], [])
        if cmd == "DESC":
            name = sql.split()[-1].split(".")[-1]
            if not db.execute(
                "SELECT 1 FROM sqlite_master WHERE name=?", (name,)
            ).fetchone():
                return {
                    "status": {"state": "FAILED", "message": "table or view not found"}
                }
            return field("id")
        m = re.search(r"\blab\.([a-z_0-9]+)\b", sql)
        assert m
        table = m[1]
        if cmd == "CREATE":
            if "CREATE TABLE" in sql:
                assert "VECTOR(FLOAT, 2)" in sql and "PRIMARY KEY (id)" in sql
                db.execute(
                    f"CREATE TABLE {table}(id TEXT PRIMARY KEY,page_content TEXT,metadata TEXT,vector TEXT)"
                )
            elif "VECTOR INDEX" in sql:
                assert '"distance.function" = "cosine_distance"' in sql
                self.server.indexes.add(("vector", table))
            else:
                assert "INVERTED INDEX" in sql and '"analyzer" = "chinese"' in sql
                self.server.indexes.add(("text", table))
            return field("ok")

        sql = sql.replace("lab." + table, table).replace(
            "json_extract_string(", "json_extract("
        )
        sql = re.sub(
            r"CAST\(('(?:[^']|'')*') AS (?:JSON|VECTOR\(\d+\))\)",
            r"\1",
            sql,
            flags=re.IGNORECASE,
        )
        sql = sql.replace("CAST(metadata AS STRING)", "metadata").replace(
            "ESCAPE '\\\\'", "ESCAPE '\\'"
        )
        if cmd == "MERGE":
            assert (
                "ON dst.id = src.id" in sql
                and "json_extract(dst.metadata, '$.dataset_id')" in sql
            )
            source = sql.split(" USING (", 1)[1].split(") AS src ON", 1)[0]
            for row in db.execute(source).fetchall():
                key, _, raw, vec = row
                meta = json.loads(raw)
                assert key == meta["doc_id"] and len(json.loads(vec)) == 2
                assert f"= '{meta['dataset_id']}'" in sql
                db.execute(
                    f"INSERT INTO {table} VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET page_content=excluded.page_content,metadata=excluded.metadata,vector=excluded.vector WHERE json_extract(metadata,'$.dataset_id')=?",
                    (*row, meta["dataset_id"]),
                )
            return field("ok")

        assert cmd in {"SELECT", "INSERT", "DELETE"}
        cur = db.execute(sql)
        if cmd == "SELECT":
            return result([x[0] for x in cur.description], cur.fetchall())
        return field("ok")


def serve():
    server = ThreadingHTTPServer(("127.0.0.1", 0), VectorSQL)
    server.failures = []
    server.indexes = set()
    db = sqlite3.connect(":memory:", check_same_thread=False)
    server.db = db
    db.create_function("COSINE_DISTANCE", 2, distance)
    db.create_function(
        "L2_DISTANCE", 2, lambda a, b: math.dist(json.loads(a), json.loads(b))
    )
    db.create_function(
        "MATCH_ALL", 2, lambda text, q: all(s in text for s in q.split())
    )
    Thread(target=server.serve_forever, daemon=True).start()
    return server


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_clickzetta import clickzetta_vector as legacy

    resolve = socket.getaddrinfo
    connect = legacy.clickzetta.connect

    def local(host, *args, **kw):
        if host != "127.0.0.1":
            raise ValueError("require loopback")
        return resolve(host, *args, **kw)

    def loopback(**kw):
        assert kw["service"] == origin
        return connect(**kw, protocol="http")

    with (
        serve() as server,
        patch.object(socket, "getaddrinfo", local),
        patch.object(legacy.clickzetta, "connect", loopback),
    ):
        origin = f"http://127.0.0.1:{server.server_port}"
        original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
        node = "064a1d74-d288-403c-8318-002f58980fe8"
        os.environ.update(NO_PROXY="*", no_proxy="*", VDB_TEST_HTTP=origin)
        cfg = legacy.ClickzettaConfig(
            username="local",
            password="test-only",
            instance="local",
            service=origin,
            workspace="demo",
            vcluster="dev",
            schema_name="lab",
        )
        writer = legacy.ClickzettaVector("LegacyCollection", cfg)
        try:
            writer.create(
                [
                    Document(
                        page_content="old format",
                        metadata={
                            "doc_id": node,
                            "dataset_id": original,
                            "document_id": original,
                        },
                    )
                ],
                [[1.0, 0.0]],
            )
            subprocess.run(
                [
                    "go",
                    "test",
                    "-race",
                    "-count=1",
                    "-v",
                    "-run",
                    "^TestStoredClickZetta$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                check=True,
            )
            for table in ("LegacyCollection", "NewCollection"):
                reader = legacy.ClickzettaVector(table, cfg)
                assert all(
                    (idx, table.lower()) in server.indexes for idx in ("text", "vector")
                )
                for hits in (
                    reader.search_by_vector([1.0, 0.0], document_ids_filter=[original]),
                    reader.search_by_full_text("Dify", document_ids_filter=[original]),
                ):
                    assert (
                        len(hits) == 1
                        and hits[0].metadata["doc_id"] == node
                        and hits[0].page_content == "Dify workflow"
                    )
        finally:
            writer._connection_pool.shutdown()
            server.shutdown()
            server.db.close()
            assert not server.failures, server.failures[:1]


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
