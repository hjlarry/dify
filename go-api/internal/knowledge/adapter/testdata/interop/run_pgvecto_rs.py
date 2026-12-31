"""Exercise both 1.21.1 vectors layouts on an empty disposable loopback database."""

import os
import subprocess
import sys
from contextlib import nullcontext
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path) -> None:
    endpoint = urlsplit(os.environ["VDB_TEST_HTTP"])
    if endpoint.hostname != "127.0.0.1" or not endpoint.port:
        raise RuntimeError("Use a disposable loopback instance")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_pgvecto_rs import pgvecto_rs
    from dify_vdb_relyt import relyt_vector
    from sqlalchemy import create_engine, inspect, text
    from sqlalchemy.engine import URL

    params = dict(
        host=endpoint.hostname,
        port=endpoint.port,
        user="postgres",
        password=os.environ["VDB_TEST_KEY"],
        database=os.environ["VDB_TEST_DATABASE"],
    )
    connection = params.copy()
    connection["username"] = connection.pop("user")
    db = create_engine(URL.create("postgresql+psycopg2", **connection))
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    with db.begin() as conn:
        conn.execute(text("CREATE EXTENSION IF NOT EXISTS vectors"))
    for backend in ("pgvecto-rs", "relyt"):
        legacy = backend == "relyt"

        def driver(name):
            if legacy:
                return relyt_vector.RelytVector(
                    name, relyt_vector.RelytConfig(**params), original
                )
            return pgvecto_rs.PGVectoRS(name, pgvecto_rs.PgvectoRSConfig(**params), 2)

        names = ["LegacyCollection", "NewCollection", "RebuiltCollection"]
        if not legacy:
            names = [name.lower() for name in names]
        if set(inspect(db).get_table_names()).intersection(names):
            raise RuntimeError("Fixture tables must not already exist")
        old = Document(
            page_content="old format",
            metadata={"doc_id": node, "document_id": original, "dataset_id": original},
        )
        table = names[0]
        try:
            with patch.object(
                relyt_vector if legacy else pgvecto_rs, "redis_client", MagicMock()
            ) as cache:
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                source = driver(table)
                source.create([old], [[1.0, 0.0]])
            with db.connect() as conn:
                before = conn.execute(
                    text(f'SELECT id::text FROM "{table}"')
                ).scalar_one()
                assert before != node
            subprocess.run(
                [
                    "go",
                    "test",
                    "-race",
                    "-v",
                    "-count=1",
                    "-run",
                    "^TestStoredPGVectoRS$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                check=True,
                env={
                    **os.environ,
                    "VDB_TEST_DRIVER": backend,
                    "VDB_TEST_PORT": str(endpoint.port),
                },
            )
            with db.connect() as conn:
                assert (
                    conn.execute(text(f'SELECT id::text FROM "{table}"')).scalar_one()
                    == before
                )
                for name, expected in zip(names, (1, 1, 257), strict=True):
                    assert (
                        conn.execute(
                            text(f'SELECT count(*) FROM "{name}"')
                        ).scalar_one()
                        == expected
                    )
            for name in names[:2]:
                reader = source if name == table else driver(name)
                # Relyt 1.21.1 renders its default empty filter as a bare WHERE.
                hits = reader.search_by_vector([1.0, 0.0], top_k=4, filter=None)
                if legacy:
                    scoped = reader.search_by_vector(
                        [1.0, 0.0], top_k=4, document_ids_filter=[original]
                    )
                    assert len(scoped) == 1 and scoped[0].metadata["doc_id"] == node
                assert len(hits) == 1 and hits[0].page_content == "Dify workflow"
                assert hits[0].metadata["doc_id"] == node
                if legacy:
                    assert hits[0].metadata["group_id"] == original
                (reader.client if legacy else reader._client).dispose()
            print(backend, "round trip passed")
        finally:
            with db.begin() as conn:
                for name in names:
                    conn.execute(text(f'DROP TABLE IF EXISTS "{name}"'))
    db.dispose()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
