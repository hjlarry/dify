"""Run the 1.21.1 and Go OSS clients against one loopback protocol fixture."""

import os
import subprocess
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from threading import Lock, Thread
from urllib.parse import parse_qs, quote, unquote, urlsplit

BUCKET = "dify-test"
ROOT = "archives/项目 + 1"
OBJECT = "upload_files/tenant/原件 + %.txt"


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def respond(self, status, data=b""):
        self.send_response(status)
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("ETag", '"f00d"')
        self.send_header("x-oss-request-id", "fixture")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)

    def request(self):
        url = urlsplit(self.path)
        base = f"/{BUCKET}/"
        path = unquote(url.path)
        if not path.startswith(base) or not self.headers.get(
            "Authorization", ""
        ).startswith(self.server.auth):
            return self.respond(403, b"<Error><Code>AccessDenied</Code></Error>")
        key = path[len(base) :]
        if not key:
            return self.list_objects(parse_qs(url.query))
        if not key.startswith(ROOT + "/"):
            return self.respond(403, b"<Error><Code>AccessDenied</Code></Error>")
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        data = self.server.objects
        with self.server.mutex:
            if self.command == "PUT":
                if self.headers.get("x-oss-forbid-overwrite") == "true" and key in data:
                    return self.respond(
                        409,
                        b"<Error><Code>FileAlreadyExists</Code><Message>exists</Message></Error>",
                    )
                data[key] = body
                return self.respond(200)
            if self.command == "DELETE":
                data.pop(key, None)
                return self.respond(204)
            if key not in data:
                return self.respond(
                    404,
                    b"<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>",
                )
            return self.respond(200, data[key])

    do_GET = do_HEAD = do_DELETE = do_PUT = request

    def list_objects(self, q):
        prefix = q["prefix"][0]
        limit = int(q["max-keys"][0])
        marker = q.get("marker", [""])[0]
        keys = sorted(
            k
            for k in self.server.objects
            if k.startswith(prefix)
            and k > marker
            and ("delimiter" not in q or "/" not in k[len(prefix) :])
        )
        more = len(keys) > limit
        keys = keys[:limit]
        xml = f"<ListBucketResult><Name>{BUCKET}</Name><Prefix>{quote(prefix)}</Prefix><EncodingType>url</EncodingType><MaxKeys>{limit}</MaxKeys><IsTruncated>{str(more).lower()}</IsTruncated>"
        if more:
            xml += f"<NextMarker>{quote(keys[-1])}</NextMarker>"
        for key in keys:
            xml += f"<Contents><Key>{quote(key)}</Key><Size>{len(self.server.objects[key])}</Size></Contents>"
        self.respond(200, (xml + "</ListBucketResult>").encode())


class Fixture(ThreadingHTTPServer):
    request_queue_size = 128


def verify(api: Path, version: str):
    if version not in ("v1", "v4"):
        raise ValueError(version)
    with Fixture(("127.0.0.1", 0), Handler) as server:
        server.objects = {}
        server.mutex = Lock()
        server.auth = "OSS " if version == "v1" else "OSS4-HMAC-SHA256 "
        Thread(target=server.serve_forever, daemon=True).start()
        endpoint = f"http://127.0.0.1:{server.server_port}"
        os.environ.update(
            STORAGE_TYPE="aliyun-oss",
            ALIYUN_OSS_BUCKET_NAME=BUCKET,
            ALIYUN_OSS_PATH=ROOT,
            ALIYUN_OSS_ENDPOINT=endpoint,
            ALIYUN_OSS_ACCESS_KEY="local",
            ALIYUN_OSS_SECRET_KEY="test-only",
            ALIYUN_OSS_REGION="cn-beijing",
            ALIYUN_OSS_AUTH_VERSION=version,
            ALIYUN_CLOUDBOX_ID="",
        )
        sys.path.insert(0, str(api.resolve()))
        from extensions.storage.aliyun_oss_storage import AliyunOssStorage

        source = AliyunOssStorage()
        assert (
            source.bucket_name == BUCKET
            and source.client.endpoint.rstrip("/") == endpoint
        )
        source.save(OBJECT, b"from python")
        assert server.objects[ROOT + "/" + OBJECT] == b"from python"
        subprocess.run(
            [
                "go",
                "test",
                "-tags",
                "storageinterop",
                "-race",
                "-count=1",
                "-v",
                "-run",
                "^TestAliyunStorageInterop$",
                "./internal/platform/blob",
            ],
            check=True,
        )
        assert source.load_once(OBJECT) == b"from go"
        assert (
            b"".join(source.load_stream("privkeys/test/private.pem"))
            == b"test-only data"
        )
        assert not source.save_if_absent(OBJECT, b"unexpected")
        print("OSS", version, "round trip passed")
        server.shutdown()


if __name__ == "__main__":
    verify(Path(sys.argv[1]), sys.argv[2])
