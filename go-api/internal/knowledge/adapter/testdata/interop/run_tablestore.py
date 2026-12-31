"""Drive the 1.21.1 and Go clients against a loopback OTS protobuf/PlainBuffer peer."""

import base64
import datetime
import hashlib
import json
import os
import subprocess
import sys
from contextlib import nullcontext
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Thread
from unittest.mock import Mock, patch

import tablestore as ots
import tablestore.protobuf.search_pb2 as s
import tablestore.protobuf.table_store_filter_pb2 as f
import tablestore.protobuf.table_store_pb2 as p
from tablestore.auth import SignV2
from tablestore.plainbuffer.plain_buffer_builder import (
    PlainBufferBuilder as Buffer,
)
from tablestore.plainbuffer.plain_buffer_builder import (
    PlainBufferCodedInputStream,
    PlainBufferInputStream,
)

ORIGINAL = "be1e2578-8f6c-432e-a173-cb23ad673c49"
NODE = "064a1d74-d288-403c-8318-002f58980fe8"
SECRET = "test-secret"


def decode(data):
    pk, columns = PlainBufferCodedInputStream(PlainBufferInputStream(data)).read_row()
    assert len(pk) == 1 and pk[0][0] == "id"
    return pk[0][1], {name: value for name, value, _ in columns}


def encode(key, columns):
    return bytes(Buffer.serialize_for_put_row([("id", key)], list(columns.items())))


def matches(query, cols):
    if query.type == s.BOOL_QUERY:
        test = s.BoolQuery.FromString(query.query)
        return all(matches(q, cols) for q in [*test.must_queries, *test.filter_queries])
    if query.type == s.MATCH_QUERY:
        test = s.MatchQuery.FromString(query.query)
        assert test.field_name == "page_content"
        return any(word in cols["page_content"] for word in test.text.split())
    if query.type == s.TERM_QUERY:
        test = s.TermQuery.FromString(query.query)
        terms = [test.term]
    else:
        assert query.type == s.TERMS_QUERY
        test = s.TermsQuery.FromString(query.query)
        terms = test.terms
    assert test.field_name == "metadata_tags"
    return any(
        bytes(Buffer.serialize_column_value(tag)) in terms
        for tag in json.loads(cols["metadata_tags"])
    )


def search(req, rows):
    assert req.columns_to_get.return_type == s.RETURN_ALL_FROM_INDEX
    q = s.SearchQuery.FromString(req.search_query)
    assert q.sort.sorter[0].score_sort.order == s.SORT_ORDER_DESC
    vector = None
    if q.query.type == s.KNN_VECTOR_QUERY:
        knn = s.KnnVectorQuery.FromString(q.query.query)
        assert knn.field_name == "vector" and knn.top_k == q.limit
        vector = knn.float32_query_vector
        test = knn.filter if knn.HasField("filter") else None
    else:
        test = q.query
    hits = []
    for key, cols in rows.items():
        if test and not matches(test, cols):
            continue
        score = (
            sum(x * y for x, y in zip(vector, json.loads(cols["vector"]), strict=True))
            if vector
            else 5
        )
        hits.append((score, encode(key, cols)))
    resp = s.SearchResponse(total_hits=len(hits), is_all_succeed=True)
    for score, row in sorted(hits, reverse=True)[: q.limit]:
        resp.rows.append(row)
        resp.search_hits.add(score=score)
    if q.limit == 71:
        resp.search_hits.add(score=42)
    if q.limit == 72:
        resp.is_all_succeed = False
    return resp


class Peer(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        assert (
            self.headers["x-ots-accesskeyid"] == "test-id"
            and self.headers["x-ots-signature"]
        )
        method = self.path[1:]
        mod = s if "Search" in method else p
        req = getattr(mod, method + "Request").FromString(body)
        resp = self.handle_rpc(method, req, getattr(mod, method + "Response")())
        raw = resp.SerializeToString()
        headers = {
            "x-ots-requestid": "local",
            "x-ots-date": datetime.datetime.now(datetime.UTC).strftime(
                "%Y-%m-%dT%H:%M:%S.%fZ"
            ),
            "x-ots-contenttype": "protocol buffer",
            "x-ots-contentmd5": base64.b64encode(hashlib.md5(raw).digest()).decode(),
        }
        signature = SignV2("utf-8").make_response_signature(self.path, headers, SECRET)
        self.send_response(200)
        self.send_header("Authorization", "OTS test-id:" + signature)
        for k, v in headers.items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def handle_rpc(self, method, req, resp):
        tables = self.server.tables
        schemas = self.server.schemas
        if method == "ListTable":
            resp.table_names.extend(tables)
            return resp
        if method == "CreateTable":
            assert req.table_meta.table_name not in tables
            assert req.table_meta.primary_key[0].name == "id"
            tables[req.table_meta.table_name] = {}
            return resp
        name = req.table_name
        rows = tables[name]
        if method == "ListSearchIndex":
            if name in schemas:
                resp.indices.add(table_name=name, index_name=name + "_idx")
            return resp
        if hasattr(req, "index_name"):
            assert req.index_name == name + "_idx"
            if method == "CreateSearchIndex":
                fields = {field.field_name: field for field in req.schema.field_schemas}
                assert fields["page_content"].analyzer == "max_word"
                assert fields["metadata_tags"].is_array and "metadata" in fields
                opts = fields["vector"].vector_options
                assert (
                    opts.metric_type == s.VM_COSINE
                    and opts.data_type == s.VD_FLOAT_32
                    and opts.dimension > 0
                )
                schemas[name] = req.schema
            elif method == "DescribeSearchIndex":
                resp.schema.CopyFrom(schemas[name])
            else:
                assert method == "Search"
                return search(req, rows)
            return resp
        resp.consumed.capacity_unit.read = 1
        resp.consumed.capacity_unit.write = 1
        if method == "GetRange":
            start = req.inclusive_start_primary_key
            key = (
                ""
                if start == Buffer.serialize_primary_key([("id", ots.INF_MIN)])
                else decode(start)[0]
            )
            assert req.exclusive_end_primary_key == Buffer.serialize_primary_key(
                [("id", ots.INF_MAX)]
            )
            keys = sorted(k for k in rows if k >= key)
            batch = [
                encode(k, {"metadata": rows[k]["metadata"]}) for k in keys[: req.limit]
            ]
            resp.rows = (
                batch[0][:4] + b"".join(row[4:] for row in batch) if batch else b""
            )
            if len(keys) > req.limit:
                resp.next_start_primary_key = bytes(
                    Buffer.serialize_primary_key([("id", keys[req.limit])])
                )
            return resp
        key, cols = decode(req.row if method == "PutRow" else req.primary_key)
        if method == "GetRow":
            resp.row = encode(key, rows[key]) if key in rows else b""
            return resp
        if req.condition.row_existence == p.EXPECT_EXIST:
            clause = f.SingleColumnValueFilter.FromString(
                f.Filter.FromString(req.condition.column_condition).filter
            )
            assert clause.comparator == f.CT_EQUAL and clause.column_name == "metadata"
            assert clause.filter_if_missing and clause.latest_version_only
            assert clause.column_value == Buffer.serialize_column_value(
                rows[key]["metadata"]
            )
        else:
            assert key not in rows
        if method == "DeleteRow":
            del rows[key]
        else:
            assert method == "PutRow"
            assert json.loads(cols["metadata"])["doc_id"] == key
            assert {
                k + "=" + str(v) for k, v in json.loads(cols["metadata"]).items()
            } == set(json.loads(cols["metadata_tags"]))
            rows[key] = cols
        return resp


def serve():
    server = ThreadingHTTPServer(("127.0.0.1", 0), Peer)
    server.tables = {}
    server.schemas = {}
    Thread(target=server.serve_forever, daemon=True).start()
    return server


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    from core.rag.models.document import Document
    from dify_vdb_tablestore import tablestore_vector as legacy

    with serve() as server, patch.object(legacy, "redis_client", Mock()) as cache:
        cache.lock.return_value = nullcontext()
        cache.get.return_value = None
        url = f"http://127.0.0.1:{server.server_port}"
        driver = legacy.TableStoreVector(
            "LegacyCollection",
            legacy.TableStoreConfig(
                endpoint=url,
                access_key_id="test-id",
                access_key_secret=SECRET,
                instance_name="test-instance",
            ),
        )
        try:
            driver.create(
                [
                    Document(
                        page_content="old format",
                        metadata={
                            "doc_id": NODE,
                            "dataset_id": ORIGINAL,
                            "document_id": ORIGINAL,
                        },
                    )
                ],
                [[1.0, 0.0]],
            )
            subprocess.run(
                [
                    "go",
                    "test",
                    "-v",
                    "-race",
                    "-count=1",
                    "-run",
                    "^TestStoredTableStore$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                env={**os.environ, "VDB_TEST_HTTP": url},
                check=True,
            )
            hits = driver.search_by_vector(
                [1.0, 0.0], top_k=3, document_ids_filter=[ORIGINAL]
            )
            assert (
                len(hits) == 1
                and hits[0].page_content == "Dify workflow"
                and hits[0].metadata["doc_id"] == NODE
            )
            hits = driver.search_by_full_text(
                "Dify", top_k=3, document_ids_filter=[ORIGINAL]
            )
            assert len(hits) == 1 and hits[0].metadata["doc_hash"] == "hash"
        finally:
            server.shutdown()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
