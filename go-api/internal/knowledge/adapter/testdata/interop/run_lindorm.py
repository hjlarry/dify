"""Check both legacy Lindorm layouts using an empty disposable loopback cluster."""

import os
import subprocess
import sys
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path, ugc: bool):
    url = os.environ["VDB_TEST_HTTP"]
    if urlsplit(url).hostname != "127.0.0.1":
        raise RuntimeError("require a disposable loopback endpoint")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_lindorm import lindorm_vector as legacy

    cfg = legacy.LindormVectorStoreConfig(
        hosts=url,
        username=os.environ["VDB_TEST_USER"],
        password=os.environ["VDB_TEST_KEY"],
        using_ugc=ugc,
        request_timeout=3,
    )
    shared = "ugc_index_2_hnsw_l2"
    names = (
        [shared] if ugc else ["legacycollection", "newcollection", "rebuiltcollection"]
    )

    def driver(prefix):
        return legacy.LindormVectorStore(
            shared if ugc else prefix, cfg, using_ugc=ugc, routing_value=prefix
        )

    writer = driver("LegacyCollection")
    client = writer._client
    if any(client.indices.exists(index=name) for name in names):
        raise RuntimeError("fixture names must be unused")
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    second = "ce9c040d-ccc6-4566-8081-61f025d49516"
    try:
        with patch.object(legacy, "redis_client", MagicMock()) as cache:
            cache.get.return_value = None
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
            writer.refresh()
        subprocess.run(
            [
                "go",
                "test",
                "-race",
                "-count=1",
                "-v",
                "-run",
                "^TestStoredLindorm$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            env={**os.environ, "VDB_TEST_UGC": str(ugc).lower()},
            check=True,
        )
        for prefix in ("LegacyCollection", "NewCollection"):
            reader = driver(prefix)
            try:
                expect = second if ugc and prefix == "NewCollection" else node
                for hits in (
                    reader.search_by_vector(
                        [1.0, 0.0], top_k=3, document_ids_filter=[original]
                    ),
                    reader.search_by_full_text("Dify", document_ids_filter=[original]),
                ):
                    assert (
                        len(hits) == 1
                        and hits[0].metadata["doc_id"] == expect
                        and hits[0].page_content == "Dify workflow"
                    )
            finally:
                reader._client.close()
        assert sum(client.count(index=n)["count"] for n in names) == 259
    finally:
        for name in names:
            client.indices.delete(index=name, ignore_unavailable=True)
        client.close()


if __name__ == "__main__":
    for shared in (False, True):
        verify(Path(sys.argv[1]), shared)
