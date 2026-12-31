"""Use Tencent's pinned Python protobuf server to verify both gRPC clients."""

import json
import os
import re
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import MagicMock, patch

import grpc
from tcvectordb.rpc.proto import olama_pb2 as pb
from tcvectordb.rpc.proto import olama_pb2_grpc as svc

ORIGINAL = "be1e2578-8f6c-432e-a173-cb23ad673c49"
NODE = "064a1d74-d288-403c-8318-002f58980fe8"


def metadata(doc):
    f = doc.fields["metadata"]
    return json.loads(f.val_json or f.val_str)


def match(doc, rule):
    if not rule:
        return True
    for clause in rule.split(" and "):
        test = re.fullmatch(r"metadata\.(dataset_id|document_id) in \((.+)\)", clause)
        assert test, clause
        if metadata(doc)[test[1]] not in json.loads("[" + test[2] + "]"):
            return False
    return True


def check_terms(got, expected):
    assert len(got) == len(expected)
    for a, (b, c) in zip(got, expected, strict=True):
        assert a.term_id == b and abs(a.score - c) < 1e-6


class Tencent(svc.SearchEngineServicer):
    def __init__(self):
        self.dbs = []
        self.specs = {}
        self.tables = {}
        self.bm25 = None

    def listDatabases(self, req, ctx):
        assert (
            dict(ctx.invocation_metadata())["authorization"]
            == "Bearer account=test&api_key=test-only"
        )
        return pb.DatabaseResponse(
            databases=self.dbs,
            info={db: pb.DatabaseItem(db_type=pb.DataType.BASE) for db in self.dbs},
        )

    def createDatabase(self, req, ctx):
        assert req.database == "test" and not self.dbs
        self.dbs.append(req.database)
        return pb.DatabaseResponse(affectedCount=1)

    def describeCollection(self, req, ctx):
        spec = self.specs.get(req.collection)
        if spec is None:
            return pb.DescribeCollectionResponse(code=15302, msg="collection missing")
        return pb.DescribeCollectionResponse(collection=spec)

    def createCollection(self, req, ctx):
        assert (
            req.collection == req.collection.lower()
            and req.collection not in self.specs
        )
        assert req.database == "test" and req.replicaNum == 2 and req.shardNum == 1
        if (
            req.collection == "stringcollection"
            and req.indexes["metadata"].fieldType == "json"
        ):
            return pb.CreateCollectionResponse(
                code=15000, msg="unsupported fieldType:json"
            )
        if "legacycollection" in self.specs and req.collection in {
            "newcollection",
            "rebuiltcollection",
        }:
            old = self.specs["legacycollection"]
            assert old.indexes == req.indexes, (old.indexes, req.indexes)
        self.specs[req.collection] = req
        self.tables[req.collection] = {}
        return pb.CreateCollectionResponse(affectedCount=1)

    def upsert(self, req, ctx):
        spec = self.specs[req.collection]
        assert req.buildIndex and 0 < len(req.documents) <= 128
        for doc in req.documents:
            assert (
                doc.id == metadata(doc)["doc_id"]
                and len(doc.vector) == spec.indexes["vector"].dimension
            )
            assert bool(doc.fields["metadata"].val_json) == (
                spec.indexes["metadata"].fieldType == "json"
            )
            if "sparse_vector" in spec.indexes:
                if self.bm25:
                    check_terms(
                        doc.sparse_vector,
                        self.bm25.encode_texts(doc.fields["text"].val_str.decode()),
                    )
            else:
                assert not doc.sparse_vector
            self.tables[req.collection][doc.id] = doc
        return pb.UpsertResponse(affectedCount=len(req.documents))

    def query(self, req, ctx):
        assert req.readConsistency == "strongConsistency"
        rows = self.tables[req.collection]
        q = req.query
        keys = q.documentIds or sorted(rows)
        result = [rows[k] for k in keys if k in rows][q.offset : q.offset + q.limit]
        return pb.QueryResponse(documents=result, count=len(result))

    def count(self, req, ctx):
        assert req.readConsistency == "strongConsistency"
        return pb.CountResponse(count=len(self.tables[req.collection]))

    def dele(self, req, ctx):
        for key in req.query.documentIds:
            del self.tables[req.collection][key]
        return pb.DeleteResponse(affectedCount=len(req.query.documentIds))

    def search(self, req, ctx):
        assert req.readConsistency == "eventualConsistency"
        q = req.search
        if q.sparse:
            assert q.rerank_params.method == "weighted"
            assert dict(q.rerank_params.weights) == {"vector": 0, "sparse_vector": 1}
            assert (
                list(q.ann[0].data[0].vector) == [0, 0]
                and q.ann[0].fieldName == "vector"
            )
            assert q.sparse[0].fieldName == "sparse_vector"
            terms = q.sparse[0].data[0].sp_vector
            tokens = {t.term_id for t in terms}
            candidates = [
                self.bm25.encode_queries(text)
                for text in ["Dify", "workflow knowledge"]
            ]
            expected = next(r for r in candidates if tokens == {x[0] for x in r})
            check_terms(terms, expected)
        else:
            assert q.params.ef == 10
        hits = []
        for doc in self.tables[req.collection].values():
            if not match(doc, q.filter):
                continue
            if q.sparse:
                score = sum(x.score for x in doc.sparse_vector if x.term_id in tokens)
                if score == 0:
                    continue
            else:
                score = sum(
                    x * y for x, y in zip(doc.vector, q.vectors[0].vector, strict=True)
                )
            item = pb.Document()
            item.CopyFrom(doc)
            item.score = score if doc.fields["metadata"].val_json else 1 - score
            hits.append((score, item))
        result = pb.SearchResult(
            documents=[d for score, d in sorted(hits, key=lambda x: -x[0])[: q.limit]]
        )
        return pb.SearchResponse(results=[result])

    hybrid_search = search


def checked(fn):
    def handle(req, ctx):
        try:
            return fn(req, ctx)
        except Exception:
            import traceback

            traceback.print_exc()
            raise

    return handle


def serve():
    s = Tencent()
    s.server = grpc.server(ThreadPoolExecutor(max_workers=4))

    # The pinned client maps RPC methods to /document/* etc. Bind exactly
    # those paths using the stock message descriptors from that same SDK.
    class Paths:
        def unary_unary(self, path, **kwargs):
            return path

    paths = svc.SearchEngineStub(Paths())
    handlers = {}
    for method in pb.DESCRIPTOR.services_by_name["SearchEngine"].methods:
        if method.name not in vars(Tencent):
            continue
        _, service, name = getattr(paths, method.name).split("/")
        handlers.setdefault(service, {})[name] = grpc.unary_unary_rpc_method_handler(
            checked(getattr(s, method.name)),
            request_deserializer=getattr(pb, method.input_type.name).FromString,
            response_serializer=getattr(pb, method.output_type.name).SerializeToString,
        )
    s.server.add_generic_rpc_handlers(
        [grpc.method_handlers_generic_handler(k, d) for k, d in handlers.items()]
    )
    s.server_port = s.server.add_insecure_port("127.0.0.1:0")
    s.server.start()
    return s


def verify(api: Path):
    sys.path.insert(0, str(api.resolve()))
    import tcvdb_text
    from core.rag.models.document import Document
    from dify_vdb_tencent import tencent_vector as legacy

    s = serve()
    s.bm25 = legacy.bm25
    url = f"http://127.0.0.1:{s.server_port}"
    cfg = legacy.TencentConfig(
        url=url,
        username="test",
        api_key="test-only",
        database="test",
        enable_hybrid_search=True,
    )
    with patch.object(legacy, "redis_client", MagicMock()) as cache:
        cache.get.return_value = None
        try:
            v = legacy.TencentVector("legacycollection", cfg)
            v.create(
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
                    "^TestStoredTencent$",
                    "./internal/knowledge/adapter/testdata/interop",
                ],
                env={
                    **os.environ,
                    "VDB_TEST_HTTP": url,
                    "DIFY_TEST_TENCENT_MODEL": str(
                        Path(tcvdb_text.__file__).parent / "data"
                    ),
                },
                check=True,
            )
            hits = v.search_by_vector(
                [1.0, 0.0], top_k=4, document_ids_filter=[ORIGINAL]
            )
            assert (
                len(hits) == 1
                and hits[0].page_content == "Dify workflow"
                and hits[0].metadata["doc_id"] == NODE
            )
            hits = v.search_by_full_text(
                "Dify", top_k=4, document_ids_filter=[ORIGINAL]
            )
            assert len(hits) == 1 and hits[0].metadata["doc_hash"] == "hash"
            old = legacy.TencentVector("stringcollection", cfg)
            hits = old.search_by_vector([1.0, 0.0], top_k=4)
            assert (
                len(hits) == 1
                and hits[0].metadata["score"] == 1
                and hits[0].metadata["is_summary"] == 1
            )
        finally:
            s.server.stop(0).wait()


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
