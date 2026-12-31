"""Use the pinned API venv and an empty Elasticsearch or Huawei CSS on loopback."""

import os
import subprocess
import sys
from contextlib import nullcontext
from functools import partial
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path) -> None:
    raw = os.environ["VDB_TEST_HTTP"]
    if not raw.startswith("http://127.0.0.1:"):
        raise RuntimeError("Use a disposable loopback instance")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document

    if os.environ.get("VDB_TEST_CSS") == "true":
        from dify_vdb_huawei_cloud import huawei_cloud_vector as legacy

        config = legacy.HuaweiCloudVectorConfig(
            hosts=raw,
            username=os.environ.get("VDB_TEST_USER", "elastic"),
            password=os.environ["VDB_TEST_KEY"],
        )
        factory = partial(legacy.HuaweiCloudVector, config=config)
    else:
        from dify_vdb_elasticsearch import elasticsearch_vector as legacy

        config = legacy.ElasticSearchConfig(
            host="127.0.0.1",
            port=urlsplit(raw).port,
            username="elastic",
            password=os.environ["VDB_TEST_KEY"],
        )
        factory = partial(legacy.ElasticSearchVector, config=config, attributes=[])
    driver = factory("LegacyCollection")
    client = driver._client
    names = ["legacycollection", "newcollection", "rebuiltcollection"]
    if any(client.indices.exists(index=name) for name in names):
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
                "^TestStoredElasticsearch$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            check=True,
        )
        for name in ("LegacyCollection", "NewCollection"):
            reader = factory(name)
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
        assert client.count(index="legacycollection")["count"] == 1
        assert client.count(index="rebuiltcollection")["count"] == 257
    finally:
        for name in names:
            client.indices.delete(index=name, ignore_unavailable=True)
        client.close()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
