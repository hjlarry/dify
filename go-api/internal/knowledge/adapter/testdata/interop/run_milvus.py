"""With the pinned API venv, run against an empty disposable Milvus on loopback."""

import os
import subprocess
import sys
from contextlib import nullcontext
from pathlib import Path
from unittest.mock import MagicMock, patch


def verify(api: Path) -> None:
    raw = os.environ["VDB_TEST_HTTP"]
    if not raw.startswith("http://127.0.0.1:"):
        raise RuntimeError("Use a disposable loopback instance")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_milvus import milvus_vector as legacy

    config = legacy.MilvusConfig(
        uri=raw, token=os.environ["VDB_TEST_KEY"], enable_hybrid_search=True
    )
    driver = legacy.MilvusVector("LegacyCollection", config)
    client = driver._client
    names = [
        "LegacyCollection",
        "NewCollection",
        "RebuiltCollection",
        "DenseCollection",
    ]
    if any(client.has_collection(name) for name in names):
        raise RuntimeError("Fixture collections must not already exist")
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    old = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )
    try:
        # One isolated creator. Exercise the original mapping and indexing calls without a Redis lease.
        with patch.object(legacy, "redis_client", MagicMock()) as cache:
            cache.get.return_value = None
            cache.lock.return_value = nullcontext()
            driver.create([old], [[1.0, 0.0]])
        subprocess.run(
            [
                "go",
                "test",
                "-v",
                "-race",
                "-count=1",
                "-run",
                "^TestStoredMilvus$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            check=True,
        )
        for name in ("LegacyCollection", "NewCollection"):
            reader = legacy.MilvusVector(name, config)
            hits = reader.search_by_vector(
                [1.0, 0.0], top_k=3, document_ids_filter=[original]
            )
            assert (
                len(hits) == 1
                and hits[0].page_content == "Dify workflow"
                and hits[0].metadata["doc_id"] == node
            )
            assert len(reader.search_by_full_text("workflow", top_k=1)) == 1
            reader._client.close()
        for name, expected in zip(names, (1, 1, 257, 1), strict=True):
            rows = client.query(
                collection_name=name,
                filter="",
                output_fields=["count(*)"],
                consistency_level="Strong",
            )
            assert rows[0]["count(*)"] == expected, (name, rows)
    finally:
        for name in names:
            if client.has_collection(name):
                client.drop_collection(name)
        client.close()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
