"""Run against a disposable FreePDB1 Dify schema with the 1.21.1 WORLD_LEXER."""

import os
import subprocess
import sys
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use an isolated Oracle loopback listener")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_oracle import oraclevector as legacy

    config = legacy.OracleVectorConfig(
        user="dify", password=os.environ["VDB_TEST_KEY"], dsn=url.netloc + "/FREEPDB1"
    )
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    tables = {
        "EMBEDDING_" + name.upper()
        for name in (
            "LegacyCollection",
            "RebuiltCollection",
            "NewCollection",
            "LongCollection",
        )
    }
    writer = legacy.OracleVector("LegacyCollection", config)
    with writer._get_connection() as db, db.cursor() as cursor:

        def existing():
            cursor.execute("SELECT table_name FROM user_tables")
            return {name for (name,) in cursor} & tables

        if existing():
            raise RuntimeError("use an empty schema")
        try:
            redis = MagicMock()
            redis.get.return_value = None
            with patch.object(legacy, "redis_client", redis):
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
                    "^TestStoredOracle$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                check=True,
            )
            for name in ("LegacyCollection", "NewCollection"):
                reader = legacy.OracleVector(name, config)
                try:
                    for hits in (
                        reader.search_by_vector(
                            [1.0, 0.0], top_k=2, score_threshold=0.9
                        ),
                        reader.search_by_full_text(
                            "Dify", top_k=2, document_ids_filter=[original]
                        ),
                    ):
                        assert (
                            len(hits) == 1
                            and hits[0].metadata["doc_id"] == node
                            and hits[0].page_content == "Dify workflow"
                        )
                    cursor.execute(f"SELECT COUNT(*) FROM {reader.table_name}")
                    assert cursor.fetchone() == (1,)
                finally:
                    reader.pool.close()
            cursor.execute("SELECT text,embedding FROM embedding_longcollection")
            text, vector = cursor.fetchone()
            assert (
                text == "业务摘要" * 5000 and list(vector) == [0.6, 0.8] + [0.0] * 3070
            )
        finally:
            writer.pool.close()
            for table in existing():
                cursor.execute(f"DROP TABLE {table} PURGE")


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
