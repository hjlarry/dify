"""Verify the release's TiDB Vector schema over authenticated TLS on a test cluster."""

import os
import subprocess
import sys
import time
from contextlib import nullcontext
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit
from uuid import uuid4

import pymysql


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use a disposable loopback TiDB server with TiFlash")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_tidb_vector import tidb_vector as legacy

    database = "dify_interop_" + uuid4().hex
    args = {
        "host": "127.0.0.1",
        "port": url.port,
        "user": os.environ["VDB_TEST_USER"],
        "password": os.environ["VDB_TEST_KEY"],
    }
    config = legacy.TiDBVectorConfig(
        **args, database=database, program_name="dify-go-interop"
    )
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    doc = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )
    with (
        pymysql.connect(
            **args, autocommit=True, ssl_verify_cert=True, ssl_verify_identity=True
        ) as db,
        db.cursor() as sql,
    ):
        sql.execute("SHOW SESSION STATUS LIKE 'Ssl_cipher'")
        assert sql.fetchone()[1]
        sql.execute("CREATE DATABASE " + database)
        try:
            with patch.object(legacy, "redis_client", MagicMock()) as cache:
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                driver = legacy.TiDBVector("legacycollection", config)
                driver.create([doc], [[1.0, 0.0]])
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredTiDBVector$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    env={**os.environ, "VDB_TEST_DATABASE": database},
                    check=True,
                )
                sql.execute("USE " + database)
                deadline = time.monotonic() + 90
                for table in ["legacycollection", "newcollection"]:
                    while True:
                        sql.execute(
                            "SELECT available FROM information_schema.tiflash_replica WHERE table_schema=%s AND table_name=%s",
                            (database, table),
                        )
                        if sql.fetchone() == (1,):
                            break
                        if time.monotonic() > deadline:
                            raise TimeoutError("TiFlash replica is unavailable")
                        time.sleep(0.5)
                    reader = legacy.TiDBVector(table, config)
                    hits = reader.search_by_vector(
                        [1.0, 0.0], top_k=4, document_ids_filter=[original]
                    )
                    assert (
                        len(hits) == 1
                        and hits[0].page_content == "Dify workflow"
                        and hits[0].metadata["doc_id"] == node
                    )
                    sql.execute("SET SESSION tidb_isolation_read_engines='tiflash'")
                    query = f"SELECT id,VEC_COSINE_DISTANCE(vector,'[1,0]') d FROM {table} ORDER BY d LIMIT 3"
                    sql.execute("EXPLAIN " + query)
                    assert any(
                        "idx_vector" in row[3] and "tiflash" in row[2]
                        for row in sql.fetchall()
                    )
                    sql.execute(query)
                    assert sql.fetchall() == ((node, 0.0),)
                    sql.execute("SET SESSION tidb_isolation_read_engines=DEFAULT")
        finally:
            sql.execute("DROP DATABASE " + database)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
