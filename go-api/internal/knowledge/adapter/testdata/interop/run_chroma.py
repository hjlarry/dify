"""With the pinned API venv, run against an empty disposable Chroma on loopback."""

import os
import subprocess
import sys
from contextlib import nullcontext
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path) -> None:
    raw = os.environ["VDB_TEST_HTTP"]
    if not raw.startswith("http://127.0.0.1:"):
        raise RuntimeError("Use a disposable loopback instance")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_chroma import chroma_vector as legacy

    config = legacy.ChromaConfig(
        host="127.0.0.1",
        port=urlsplit(raw).port,
        tenant="default_tenant",
        database="default_database",
        auth_provider="chromadb.auth.token_authn.TokenAuthClientProvider",
        auth_credentials=os.environ["VDB_TEST_KEY"],
    )
    driver = legacy.ChromaVector("legacycollection", config)
    client = driver._client
    names = ["legacycollection", "newcollection", "rebuiltcollection"]
    if set(names).intersection(
        collection.name for collection in client.list_collections()
    ):
        raise RuntimeError("Fixture indexes must not already exist")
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
                "^TestStoredChroma$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            check=True,
        )
        for name in names[:2]:
            reader = legacy.ChromaVector(name, config)
            hits = reader.search_by_vector(
                [1.0, 0.0], top_k=3, document_ids_filter=[original]
            )
            assert (
                len(hits) == 1
                and hits[0].page_content == "Dify workflow"
                and hits[0].metadata["doc_id"] == node
            )
            assert not reader.search_by_full_text("workflow", top_k=1)
        for name, count in zip(names, (1, 1, 257), strict=True):
            assert client.get_collection(name).count() == count
    finally:
        created = {c.name for c in client.list_collections()}
        for name in names:
            if name in created:
                client.delete_collection(name)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
