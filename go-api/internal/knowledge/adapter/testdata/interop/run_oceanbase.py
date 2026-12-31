"""Cross-check the 1.21.1 OceanBase driver against a disposable OceanBase or SeekDB."""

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
        raise RuntimeError("use a disposable loopback OceanBase or SeekDB server")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_oceanbase import oceanbase_vector as legacy

    database = "dify_interop_" + uuid4().hex
    args = {
        "host": "127.0.0.1",
        "port": url.port,
        "user": os.environ["VDB_TEST_USER"],
        "password": os.environ["VDB_TEST_KEY"],
    }
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    doc = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )

    def driver(name, metric="l2"):
        config = legacy.OceanBaseVectorConfig(
            **args, database=database, enable_hybrid_search=True, metric_type=metric
        )
        return legacy.OceanBaseVector(name, config)

    with pymysql.connect(**args, autocommit=True) as db, db.cursor() as sql:
        sql.execute("CREATE DATABASE " + database)
        try:
            with patch.object(legacy, "redis_client", MagicMock()) as cache:
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                driver("legacycollection").create([doc], [[1.0, 0.0]])
                for metric, expected in [("inner_product", -0.6), ("cosine", 0.6)]:
                    d = driver("legacy_" + metric, metric)
                    d.create([doc], [[0.6, 0.8]])
                    hits = d.search_by_vector([1.0, 0.0], top_k=2, score_threshold=-2.0)
                    assert (
                        len(hits) == 1
                        and abs(hits[0].metadata["score"] - expected) < 1e-6
                    )
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredOceanBase$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    check=True,
                    env={**os.environ, "VDB_TEST_DATABASE": database},
                )
                for table in ("legacycollection", "newcollection"):
                    reader = driver(table)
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
                    sql.execute(f"SHOW CREATE TABLE {database}.{table}")
                    ddl = sql.fetchone()[1].lower()
                    assert (
                        "vector_index" in ddl
                        and "fulltext_index_for_col_text" in ddl
                        and "idx_metadata_doc_id" in ddl
                    )
        finally:
            sql.execute("DROP DATABASE " + database)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
