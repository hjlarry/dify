"""Check Dify 1.21.1 and Go against a disposable loopback IRIS namespace."""

import os
import subprocess
import sys
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit
from uuid import uuid4


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use a disposable IRIS loopback listener")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_iris import iris_vector as legacy

    schema = "dify" + uuid4().hex[:7]
    config = legacy.IrisVectorConfig(
        IRIS_HOST=url.hostname,
        IRIS_SUPER_SERVER_PORT=url.port,
        IRIS_USER="_SYSTEM",
        IRIS_PASSWORD=os.environ["VDB_TEST_KEY"],
        IRIS_DATABASE="USER",
        IRIS_SCHEMA=schema,
        IRIS_TEXT_INDEX=True,
    )
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    writer = legacy.IrisVector("LegacyCollection", config)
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
                "^TestStoredIRIS$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            env={**os.environ, "VDB_TEST_SCHEMA": schema},
            check=True,
        )
        for name in ("LegacyCollection", "NewCollection"):
            reader = legacy.IrisVector(name, config)
            for hits in (
                reader.search_by_vector([1.0, 0.0], top_k=2, score_threshold=0.9),
                reader.search_by_full_text("Dify", top_k=2),
            ):
                assert (
                    len(hits) == 1
                    and hits[0].metadata["doc_id"] == node
                    and hits[0].page_content == "Dify workflow"
                )
            reader.delete_by_metadata_field("document_id", original)
            if reader.text_exists(node):
                # IRIS 2026.1 compares the CLOB reference in the old
                # metadata LIKE predicate. Verify its JSON spacing and
                # also exercise the old driver's ID-based deletion.
                with reader._get_cursor() as cursor:
                    cursor.execute(
                        f"SELECT meta FROM {schema}.{reader.table_name} WHERE id=?",
                        (node,),
                    )
                    assert f'"document_id": "{original}"' in cursor.fetchone()[0]
                print("1.21.1 direct CLOB LIKE did not match; checking deletion by ID")
                reader.delete_by_ids([node])
                assert not reader.text_exists(node)
        reader = legacy.IrisVector("WithoutText", config)
        with reader._get_cursor() as cursor:
            cursor.execute(
                f"SELECT text FROM {schema}.{reader.table_name} WHERE id=?", (node,)
            )
            assert cursor.fetchone()[0] == "Dify 10%_ " + "业务摘要📖" * 3400
    finally:
        with writer._get_cursor() as cursor:
            cursor.execute(f"DROP SCHEMA {schema} CASCADE")
        writer.pool.close_all()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
