"""Check MatrixOne with the pinned mo-vector client in an isolated database."""

import os
import subprocess
import sys
from contextlib import nullcontext
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit
from uuid import uuid4

import pymysql


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use a disposable loopback MatrixOne server")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_matrixone import matrixone_vector as legacy

    database = "dify_interop_" + uuid4().hex
    args = {
        "host": "127.0.0.1",
        "port": url.port,
        "user": "dump",
        "password": os.environ["VDB_TEST_KEY"],
    }
    cfg = legacy.MatrixoneConfig(**args, database=database, metric="l2")
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    doc = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )
    with pymysql.connect(**args, autocommit=True) as db, db.cursor() as sql:
        sql.execute("CREATE DATABASE " + database)
        try:
            with patch.object(legacy, "redis_client", MagicMock()) as cache:
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                driver = legacy.MatrixoneVector("LegacyCollection", cfg)
                driver.create([doc], [[1.0, 0.0]])
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredMatrixOne$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    env={**os.environ, "VDB_TEST_DATABASE": database},
                    check=True,
                )
                cache.get.return_value = 1
                for table in ["LegacyCollection", "NewCollection"]:
                    reader = legacy.MatrixoneVector(table, cfg)
                    hits = reader.search_by_vector(
                        [1.0, 0.0], top_k=4, document_ids_filter=[original]
                    )
                    assert (
                        len(hits) == 1
                        and hits[0].page_content == "Dify workflow"
                        and hits[0].metadata["doc_id"] == node
                    )
                    hits = reader.search_by_full_text(
                        "Dify", top_k=3, document_ids_filter=[original]
                    )
                    assert len(hits) == 1 and hits[0].page_content == "Dify workflow"
        finally:
            sql.execute("DROP DATABASE " + database)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
