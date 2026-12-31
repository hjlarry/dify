"""From go-api run with "$REFERENCE_API/.venv/bin/python" -B and the Qdrant 1.8.3 executable path."""

import os
import secrets
import socket
import subprocess
import sys
import tempfile
import time
import uuid
from pathlib import Path

from qdrant_client import QdrantClient
from qdrant_client.http import models


def port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def verify(endpoint, key):
    client = QdrantClient(url=endpoint, api_key=key, timeout=10)
    collection = "LegacyCollection"
    group = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    other = "710ad61c-6c3b-4e2c-9bea-bb723c3e8d70"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    second = "ce9c040d-ccc6-4566-8081-61f025d49516"
    client.create_collection(
        collection,
        vectors_config=models.VectorParams(size=2, distance=models.Distance.COSINE),
    )
    client.upsert(
        collection,
        [
            models.PointStruct(
                id=point,
                vector=[1.0, 0.0],
                payload={
                    "group_id": dataset,
                    "page_content": "old format",
                    "metadata": {
                        "doc_id": point,
                        "document_id": dataset,
                        "dataset_id": dataset,
                    },
                },
            )
            for point, dataset in [(node, group), (second, other)]
        ],
    )
    subprocess.run(
        [
            "go",
            "test",
            "-race",
            "-count=1",
            "-run",
            "^TestStoredQdrant$",
            "-v",
            "./internal/knowledge/adapter/testdata/interop",
        ],
        env={**os.environ, "VDB_TEST_HTTP": endpoint, "VDB_TEST_KEY": key},
        check=True,
    )
    retained, cursor = client.scroll("RebuiltCollection", limit=512)
    assert cursor is None and len(retained) == 257
    assert all(row.payload["page_content"] == "current" for row in retained)
    records, _ = client.scroll(collection, limit=10)
    assert len(records) == 1, records
    assert records[0].id == str(
        uuid.uuid5(uuid.NAMESPACE_URL, f"dify:qdrant:{group}:{node}")
    )
    assert records[0].payload["page_content"] == "Dify workflow"
    assert records[0].payload["metadata"]["doc_id"] == node
    client.close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as root:
        http, grpc = port(), port()
        key = secrets.token_hex(16)
        env = {
            "QDRANT__SERVICE__HOST": "127.0.0.1",
            "QDRANT__SERVICE__API_KEY": key,
            "QDRANT__SERVICE__HTTP_PORT": str(http),
            "QDRANT__SERVICE__GRPC_PORT": str(grpc),
        }
        proc = subprocess.Popen(
            [Path(sys.argv[1]).resolve(), "--disable-telemetry"],
            cwd=root,
            env=env,
            stdout=subprocess.DEVNULL,
        )
        try:
            for attempt in range(200):
                if proc.poll() is not None:
                    raise RuntimeError("Qdrant exited")
                try:
                    with socket.create_connection(("127.0.0.1", http), timeout=0.2):
                        break
                except OSError:
                    time.sleep(0.05)
            verify(f"http://127.0.0.1:{http}", key)
        finally:
            proc.terminate()
            proc.wait(timeout=10)
