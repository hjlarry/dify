"""Check the 1.21.1 RDS MySQL vector client. Use a disposable loopback endpoint."""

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
        raise RuntimeError("use a disposable loopback MySQL server")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_alibabacloud_mysql import alibabacloud_mysql_vector as legacy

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

    def driver(name, metric="cosine"):
        config = legacy.AlibabaCloudMySQLVectorConfig(
            **args, database=database, max_connection=1, distance_function=metric
        )
        return legacy.AlibabaCloudMySQLVector(name, config)

    with pymysql.connect(**args, autocommit=True) as db, db.cursor() as sql:
        sql.execute("SELECT VERSION()")
        mariadb = "MariaDB" in sql.fetchone()[0]
        sql.execute("CREATE DATABASE " + database)
        try:
            sql.execute("USE " + database)
            with patch.object(legacy, "redis_client", MagicMock()) as cache:
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                if mariadb:
                    # MariaDB speaks the RDS vector dialect but lacks MySQL's
                    # functional index syntax and ngram parser. Only replace
                    # these two secondary indexes in the local fixture.
                    for table in (
                        "legacycollection",
                        "legacyeuclidean",
                        "newcollection",
                        "rebuiltcollection",
                    ):
                        metric = "euclidean" if table == "legacyeuclidean" else "cosine"
                        key = driver(table, metric).index_hash
                        sql.execute(
                            legacy.SQL_CREATE_TABLE.format(
                                table_name=table,
                                dimension=2,
                                hnsw_m=6,
                                distance_function=metric,
                            )
                        )
                        sql.execute(f"""ALTER TABLE {table} ADD COLUMN document_id VARCHAR(36)
                          AS (JSON_UNQUOTE(JSON_EXTRACT(meta,'$.document_id'))) VIRTUAL,
                          ADD INDEX idx_{key}_meta(document_id)""")
                        sql.execute(
                            f"CREATE FULLTEXT INDEX idx_{key}_text ON {table} (text)"
                        )
                for table, metric, vector in [
                    ("legacycollection", "cosine", [1.0, 0.0]),
                    ("legacyeuclidean", "euclidean", [0.6, 0.8]),
                ]:
                    writer = driver(table, metric)
                    if mariadb:
                        writer.add_texts([doc], [vector])
                    else:
                        writer.create([doc], [vector])
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredAlibabaCloudMySQL$",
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
        finally:
            sql.execute("DROP DATABASE " + database)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
