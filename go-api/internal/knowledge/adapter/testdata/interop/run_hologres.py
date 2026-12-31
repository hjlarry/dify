"""Check the pinned Hologres SDK in an empty, disposable loopback database."""

import os
import subprocess
import sys
from contextlib import nullcontext
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit
from uuid import uuid4

import psycopg
from holo_search_sdk.backend.connection import HoloConnect
from psycopg import sql


def postgres_fixture(db):
    # Exercise reads, writes and migrations with real pgvector math. HGraph
    # and the managed tokenizer require Hologres and are outside this fixture.
    db.execute("CREATE EXTENSION vector")
    db.execute("""CREATE FUNCTION approx_cosine_distance(real[],real[]) RETURNS float8 LANGUAGE SQL
               AS $$ SELECT $1::vector <=> $2::vector $$""")
    db.execute("""CREATE FUNCTION text_search(text,text) RETURNS float8 LANGUAGE SQL
               AS $$ SELECT ts_rank(to_tsvector('simple',$1),plainto_tsquery('simple',$2)) $$""")


def verify(api: Path, local: bool):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use a disposable loopback instance")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_hologres import hologres_vector as legacy

    schema = "dify_interop_" + uuid4().hex
    name = sql.Identifier(schema)
    cfg = legacy.HologresVectorConfig(
        host=url.hostname,
        port=url.port,
        database=os.environ["VDB_TEST_DATABASE"],
        access_key_id=os.environ["VDB_TEST_USER"],
        access_key_secret=os.environ["VDB_TEST_KEY"],
        schema_name=schema,
    )
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    doc = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )
    ddl = []
    execute = HoloConnect.execute

    def capture(conn, query, *args, **kwargs):
        stmt = query if isinstance(query, str) else query.as_string(conn._connection)
        if stmt.lstrip().startswith(("CALL set_table_property", "CREATE INDEX")):
            ddl.append(stmt)
            return None
        return execute(conn, query, *args, **kwargs)

    with psycopg.connect(
        host=cfg.host,
        port=cfg.port,
        dbname=cfg.database,
        user=cfg.access_key_id,
        password=cfg.access_key_secret,
        autocommit=True,
    ) as db:
        db.execute(sql.SQL("CREATE SCHEMA {}").format(name))
        try:
            db.execute(sql.SQL("SET search_path TO {}").format(name))
            if local:
                postgres_fixture(db)
            with (
                patch.object(legacy, "redis_client", MagicMock()) as cache,
                patch.object(HoloConnect, "execute", capture)
                if local
                else nullcontext(),
            ):
                cache.get.return_value = None
                cache.lock.return_value = nullcontext()
                writer = legacy.HologresVector("LegacyCollection", cfg)
                try:
                    writer.create([doc], [[1.0, 0.0]])
                    if local:
                        assert (
                            len(ddl) == 2
                            and "HGraph" in ddl[0]
                            and "rabitq" in ddl[0]
                            and "USING FULLTEXT" in ddl[1]
                        )
                        for table in (
                            "embedding_newcollection",
                            "embedding_rebuiltcollection",
                        ):
                            db.execute(
                                sql.SQL(
                                    "CREATE TABLE {} (LIKE embedding_legacycollection INCLUDING ALL)"
                                ).format(sql.Identifier(table))
                            )
                finally:
                    writer._client.disconnect()
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredHologres$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    check=True,
                    env={**os.environ, "VDB_TEST_SCHEMA": schema},
                )
                for table in ("LegacyCollection", "NewCollection"):
                    reader = legacy.HologresVector(table, cfg)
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
                        reader._client.disconnect()
        finally:
            db.execute(sql.SQL("DROP SCHEMA {} CASCADE").format(name))


if __name__ == "__main__":
    verify(Path(sys.argv[1]), "--postgres" in sys.argv[2:])
