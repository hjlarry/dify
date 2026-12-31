"""Replay the SQL adapter on an empty loopback PostgreSQL database with pgvector."""

import os
import subprocess
import sys
from contextlib import closing
from pathlib import Path
from urllib.parse import urlsplit
from uuid import uuid4

import psycopg2
import psycopg2.pool


def verify(api: Path):
    url = urlsplit(os.environ["VDB_TEST_HTTP"])
    if url.hostname != "127.0.0.1" or not url.port:
        raise RuntimeError("use a disposable loopback PostgreSQL server")
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_analyticdb import analyticdb_vector_sql as legacy

    schema = "dify_interop_" + uuid4().hex
    args = {
        "host": url.hostname,
        "port": url.port,
        "user": os.environ["VDB_TEST_USER"],
        "password": os.environ["VDB_TEST_KEY"],
    }
    original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
    node = "064a1d74-d288-403c-8318-002f58980fe8"
    doc = Document(
        page_content="old format",
        metadata={"doc_id": node, "dataset_id": original, "document_id": original},
    )
    cfg = legacy.AnalyticdbVectorBySqlConfig(
        host=url.hostname,
        port=url.port,
        account=args["user"],
        account_password=args["password"],
        namespace=schema,
        min_connection=1,
        max_connection=2,
    )
    with (
        closing(psycopg2.connect(**args, database="postgres")) as db,
        db.cursor() as sql,
    ):
        db.autocommit = True
        # Refuse to reuse an existing database. All fixture objects live
        # exclusively inside the new database.
        sql.execute("CREATE DATABASE knowledgebase")
        try:
            pool = psycopg2.pool.SimpleConnectionPool(
                1, 2, **args, database="knowledgebase"
            )
            try:

                def driver(table):
                    return legacy.AnalyticdbVectorBySql(
                        table, cfg, initialized_pool=pool
                    )

                writer = driver("LegacyCollection")
                with writer._get_cursor() as cur:
                    cur.execute("CREATE SCHEMA " + schema)
                    cur.execute("""CREATE EXTENSION vector;
                        CREATE FUNCTION arr_cosine(real[],real[]) RETURNS float8 LANGUAGE SQL
                        AS $$ SELECT $1::vector <=> $2::vector $$;
                        CREATE OPERATOR <=> (LEFTARG=real[],RIGHTARG=real[],PROCEDURE=arr_cosine);
                        CREATE TEXT SEARCH CONFIGURATION zh_cn (COPY = simple);
                        CREATE FUNCTION public.to_tsquery_from_text(txt text,lang regconfig DEFAULT 'english'::regconfig)
                        RETURNS tsquery LANGUAGE sql IMMUTABLE STRICT AS $f$
                        SELECT to_tsquery(lang, COALESCE(string_agg(split_part(word, ':', 1), ' | '), ''))
                        FROM (SELECT unnest(string_to_array(to_tsvector(lang,txt)::text, ' ')) AS word) AS words_only;$f$""")
                    for table in (
                        "legacycollection",
                        "newcollection",
                        "rebuiltcollection",
                    ):
                        cur.execute(f"""CREATE TABLE {schema}.{table} (id text PRIMARY KEY,vector real[],ref_doc_id text,
                                page_content text,metadata_ jsonb,to_tsvector TSVECTOR)""")
                writer.add_texts([doc], [[1.0, 0.0]])
                with writer._get_cursor() as cur:
                    cur.execute(f"SELECT id FROM {schema}.legacycollection")
                    row_id = cur.fetchone()[0]
                    assert row_id != node
                subprocess.run(
                    [
                        "go",
                        "test",
                        "-v",
                        "-race",
                        "-count=1",
                        "-run",
                        "^TestStoredAnalyticSQL$",
                        "./internal/knowledge/adapter/testdata/interop",
                    ],
                    check=True,
                    env={**os.environ, "VDB_TEST_SCHEMA": schema},
                )
                with writer._get_cursor() as cur:
                    cur.execute(f"SELECT id,ref_doc_id FROM {schema}.legacycollection")
                    assert cur.fetchall() == [(row_id, node)]
                for table in ("LegacyCollection", "NewCollection"):
                    reader = driver(table)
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
                pool.closeall()
        finally:
            sql.execute("DROP DATABASE knowledgebase")


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
