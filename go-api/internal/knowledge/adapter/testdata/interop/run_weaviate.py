"""Run from go-api with "$REFERENCE_API/.venv/bin/python" -B and the Weaviate executable path."""

import os
import secrets
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
import uuid
from pathlib import Path

import weaviate
import weaviate.classes.config as wc
from weaviate.classes.init import Auth


def ports():
    while True:
        sockets = []
        try:
            with socket.socket() as first:
                # Weaviate starts six listeners in sequence. Avoid the OS
                # ephemeral range while parallel tests open client connections.
                base = 18000 + secrets.randbelow(14000)
                first.bind(("127.0.0.1", base))
                for offset in range(1, 6):
                    session = socket.socket()
                    sockets.append(session)
                    session.bind(("127.0.0.1", base + offset))
                return base
        except OSError:
            continue
        finally:
            for session in sockets:
                session.close()


def exercise(port, key):
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    group = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    with weaviate.connect_to_local(
        host="127.0.0.1",
        port=port,
        grpc_port=port + 1,
        auth_credentials=Auth.api_key(key),
    ) as client:
        for name in ["LegacyCollection", "UnnamedLegacy"]:
            named = name == "LegacyCollection"
            col = client.collections.create(
                name,
                properties=[
                    wc.Property(name=k, data_type=wc.DataType.TEXT)
                    for k in ["text", "doc_id", "document_id"]
                ],
                **(
                    {"vector_config": wc.Configure.Vectors.self_provided()}
                    if named
                    else {"vectorizer_config": wc.Configure.Vectorizer.none()}
                ),
            )
            col.data.insert(
                uuid=uuid.uuid5(uuid.NAMESPACE_URL, "old format"),
                properties={"doc_id": node, "document_id": group, "text": "old format"},
                vector={"default": [1.0, 0.0]} if named else [1.0, 0.0],
            )
        subprocess.run(
            [
                "go",
                "test",
                "-race",
                "-count=1",
                "-v",
                "-run",
                "^TestStoredWeaviate$",
                "./internal/knowledge/adapter/testdata/interop",
            ],
            env={
                **os.environ,
                "VDB_TEST_HTTP": f"http://127.0.0.1:{port}",
                "VDB_TEST_KEY": key,
            },
            check=True,
        )
        rebuilt = client.collections.use("RebuiltCollection").query.fetch_objects(limit=512).objects
        assert len(rebuilt) == 257
        assert all(row.properties["text"] == "current" for row in rebuilt)
        for name in ("LegacyCollection", "NewCollection", "UnnamedLegacy"):
            col = client.collections.use(name)
            records = col.query.fetch_objects(limit=10).objects
            assert len(records) == 1, records
            if name != "UnnamedLegacy":
                assert str(records[0].uuid) == node
                assert records[0].properties["text"] == "Dify workflow"


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as root:
        base = ports()
        key = secrets.token_hex(20)
        env = {
            "PERSISTENCE_DATA_PATH": root + "/data",
            "CLUSTER_HOSTNAME": "isolated",
            "CLUSTER_BIND_ADDR": "127.0.0.1",
            "CLUSTER_ADVERTISE_ADDR": "127.0.0.1",
            "CLUSTER_IN_LOCALHOST": "true",
            "RAFT_BOOTSTRAP_EXPECT": "1",
            "GRPC_LISTEN_ADDRESS": "127.0.0.1",
            "GRPC_PORT": str(base + 1),
            "CLUSTER_GOSSIP_BIND_PORT": str(base + 2),
            "CLUSTER_DATA_BIND_PORT": str(base + 3),
            "RAFT_PORT": str(base + 4),
            "RAFT_JOIN": f"isolated:{base + 4}",
            "RAFT_INTERNAL_RPC_PORT": str(base + 5),
            "DISABLE_TELEMETRY": "true",
            "PROFILING_DISABLE": "true",
            "AUTHENTICATION_ANONYMOUS_ACCESS_ENABLED": "false",
            "AUTHENTICATION_APIKEY_ENABLED": "true",
            "AUTHENTICATION_APIKEY_ALLOWED_KEYS": key,
            "AUTHENTICATION_APIKEY_USERS": "integration",
            "DEFAULT_VECTORIZER_MODULE": "none",
            "ASYNC_INDEXING": "false",
            "LOG_LEVEL": "error",
        }
        proc = subprocess.Popen(
            [
                Path(sys.argv[1]).resolve(),
                "--host",
                "127.0.0.1",
                "--port",
                str(base),
                "--scheme",
                "http",
            ],
            env=env,
            cwd=root,
        )
        try:
            for _ in range(200):
                if proc.poll() is not None:
                    raise RuntimeError("Weaviate exited")
                try:
                    with urllib.request.urlopen(
                        f"http://127.0.0.1:{base}/v1/.well-known/ready", timeout=0.5
                    ) as response:
                        if response.status == 200:
                            break
                except OSError:
                    time.sleep(0.1)
            else:
                raise RuntimeError("Weaviate did not become ready")
            exercise(base, key)
        finally:
            proc.terminate()
            proc.wait(timeout=20)
