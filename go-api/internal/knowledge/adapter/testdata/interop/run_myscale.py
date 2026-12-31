"""Populate an isolated MyScale database from Dify 1.21.1 and exercise Go and Python."""

import os
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit
from uuid import uuid4


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use a disposable MyScale loopback listener")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_myscale import myscale_vector as legacy

    db = "dify_interop_" + uuid4().hex
    config = legacy.MyScaleConfig(
        host=url.hostname,
        port=url.port,
        user=os.environ["VDB_TEST_USER"],
        password=os.environ["VDB_TEST_KEY"],
        database=db,
        fts_params="",
    )
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    writer = legacy.MyScaleVector("legacycollection", config)
    try:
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
                "^TestStoredMyScale$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            env={**os.environ, "VDB_TEST_DATABASE": db},
            check=True,
        )
        for table in ("legacycollection", "newcollection"):
            reader = legacy.MyScaleVector(table, config)
            try:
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
                reader._client.close()
    finally:
        writer._client.command(f"DROP DATABASE IF EXISTS {db} SYNC")
        writer._client.close()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
