"""Use temporary collections in the default scope in a disposable Couchbase bucket."""

import os
import subprocess
import sys
import time
from ipaddress import ip_address
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path):
    host = os.environ["VDB_TEST_COUCHBASE"]
    u = urlsplit(host)
    if (
        u.scheme != "couchbase"
        or not u.hostname
        or not ip_address(u.hostname).is_private
    ):
        raise RuntimeError("test requires a disposable private server")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_couchbase import couchbase_vector as legacy

    scope = "_default"
    cfg = legacy.CouchbaseConfig(
        connection_string=host,
        user=os.environ["VDB_TEST_USER"],
        password=os.environ["VDB_TEST_KEY"],
        bucket_name=os.environ["VDB_TEST_BUCKET"],
        scope_name=scope,
    )
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    writer = legacy.CouchbaseVector("LegacyCollection", cfg)
    manager = writer._bucket.collections()
    names = {"LegacyCollection", "NewCollection", "RebuiltCollection"}

    def created():
        return {
            c.name
            for s in manager.get_all_scopes()
            if s.name == scope
            for c in s.collections
        } & names

    def indexes():
        return {
            i.name.split(".")[-1]
            for i in writer._scope.search_indexes().get_all_indexes()
        } & {name + "_search" for name in names}

    if created() or indexes():
        writer._cluster.close()
        raise RuntimeError("use a fresh test bucket")
    try:
        cache = MagicMock()
        cache.get.return_value = None
        with patch.object(legacy, "redis_client", cache):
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
        search = writer._scope.search_indexes()
        index_id = search.get_index("LegacyCollection_search").uuid
        subprocess.run(
            [
                "go",
                "test",
                "-race",
                "-count=1",
                "-v",
                "-run",
                "^TestStoredCouchbase$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            env={**os.environ, "VDB_TEST_SCOPE": scope},
            check=True,
        )
        assert index_id and search.get_index("LegacyCollection_search").uuid == index_id
        for table in ("LegacyCollection", "NewCollection"):
            reader = legacy.CouchbaseVector(table, cfg)
            try:
                for fn, q in (
                    (reader.search_by_vector, [1.0, 0.0]),
                    (reader.search_by_full_text, "Dify"),
                ):
                    for _ in range(60):
                        hits = fn(q, top_k=4)
                        if (
                            len(hits) == 1
                            and hits[0].metadata["doc_id"] == node
                            and hits[0].page_content == "Dify workflow"
                        ):
                            break
                        time.sleep(0.25)
                    else:
                        raise AssertionError((table, fn.__name__, hits))
            finally:
                reader._cluster.close()
    finally:
        idx = writer._scope.search_indexes()
        for name in indexes():
            idx.drop_index(name)
        for name in created():
            manager.drop_collection(scope, name)
        writer._cluster.close()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
