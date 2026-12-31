"""Use a disposable loopback openGauss or Vastbase tenant with database creation privileges."""

import os
import subprocess
import sys
from contextlib import closing
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit
from uuid import uuid4

import psycopg2


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    backend = os.environ["VDB_TEST_DRIVER"]
    if (
        url.hostname != "127.0.0.1"
        or not url.port
        or backend not in ("opengauss", "vastbase")
    ):
        raise RuntimeError("use a disposable loopback openGauss or Vastbase server")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document

    if backend == "opengauss":
        from dify_vdb_opengauss import opengauss as legacy

        driver, config = legacy.OpenGauss, legacy.OpenGaussConfig
    else:
        from dify_vdb_vastbase import vastbase_vector as legacy

        driver, config = legacy.VastbaseVector, legacy.VastbaseVectorConfig

    database = "dify_interop_" + uuid4().hex
    args = {
        "host": url.hostname,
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
    cfg = config(**args, database=database, min_connection=1, max_connection=2)
    with (
        closing(
            psycopg2.connect(**args, database=os.getenv("VDB_TEST_ADMIN_DB", "dify"))
        ) as db,
        db.cursor() as sql,
    ):
        db.autocommit = True
        sql.execute("CREATE DATABASE " + database)
        try:
            with patch.object(legacy, "redis_client", MagicMock()) as cache:
                cache.get.return_value = None
                writer = driver("LegacyCollection", cfg)
                try:
                    writer.create([doc], [[1.0, 0.0]])
                finally:
                    writer.pool.closeall()
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredGauss$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    check=True,
                    env={**os.environ, "VDB_TEST_DATABASE": database},
                )
                for table in ("LegacyCollection", "NewCollection"):
                    reader = driver(table, cfg)
                    try:
                        for hits in (
                            reader.search_by_vector([1.0, 0.0], top_k=4),
                            reader.search_by_full_text("Dify", top_k=4),
                        ):
                            assert (
                                len(hits) == 1
                                and hits[0].metadata["doc_id"] == node
                                and hits[0].page_content == "Dify workflow"
                            )
                        with reader._get_cursor() as cur:
                            cur.execute(
                                "SELECT indexdef FROM pg_indexes WHERE tablename=%s",
                                ("embedding_" + table.lower(),),
                            )
                            definitions = " ".join(
                                row[0] for row in cur.fetchall()
                            ).lower()
                            if backend == "opengauss":
                                assert "hnsw" in definitions
                            else:
                                assert (
                                    "graph_index" in definitions
                                    and "fulltext" in definitions
                                )
                    finally:
                        reader.pool.closeall()
        finally:
            sql.execute("DROP DATABASE " + database)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
