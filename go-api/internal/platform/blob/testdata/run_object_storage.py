"""Run the 1.21.1 and Go object storage clients against one loopback protocol fixture."""

import json
import os
import socket
from unittest.mock import patch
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
    root = ROOT + "/"
    protocol = "oss"

    def failure(self, status, code):
        data = f"<Error><Code>{code}</Code><Message>fixture</Message></Error>".encode()
        return self.respond(status, data)

    def log_message(self, *args):
        pass

    def respond(self, status, data=b"", uploaded=None):
        self.send_response(status)
        self.send_header("Content-Length", str(len(data)))
        if self.protocol in ("tos", "cos") and status == 200:
            from tos.utils import Crc64

            digest = Crc64()
            digest(data if uploaded is None else uploaded)
            self.send_header(f"x-{self.protocol}-hash-crc64ecma", str(digest.crc))
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("ETag", '"f00d"')
        self.send_header(f"x-{self.protocol}-request-id", "fixture")
        self.send_header("Last-Modified", "Tue, 12 May 2026 10:14:00 GMT")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(data)

    def request(self):
        url = urlsplit(self.path)
        base = (
            "/"
            if self.protocol == "cos" or self.headers["Host"].startswith(BUCKET + ".")
            else f"/{BUCKET}/"
        )
        path = unquote(url.path)
        if path == f"/{BUCKET}" and url.query:
            path += "/"
        if not path.startswith(base) or not self.headers.get(
            "Authorization", ""
        ).startswith(self.server.auth):
            return self.failure(403, "AccessDenied")
        key = path[len(base) :]
        if not key:
            if self.command == "HEAD":
                return self.respond(200)
            if url.query in ("versioning", "versioning="):
                return self.respond(200, b"<VersioningConfiguration/>")
            return self.list_objects(parse_qs(url.query))
        if not key.startswith(self.root):
            return self.failure(403, "AccessDenied")
        body = self.rfile.read(int(self.headers.get("Content-Length", "0")))
        data = self.server.objects
        with self.server.mutex:
            if self.command == "PUT":
                if (
                    self.headers.get(f"x-{self.protocol}-forbid-overwrite", "").lower()
                    == "true"
                    and key in data
                ):
                    return self.failure(409, "FileAlreadyExists")
                data[key] = body
                return self.respond(200, uploaded=body)
            if self.command == "DELETE":
                data.pop(key, None)
                return self.respond(204)
            if key not in data:
                return self.failure(404, "NoSuchKey")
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


class OBSHandler(Handler):
    root = ""
    protocol = "obs"

    def failure(self, status, code):
        if code == "FileAlreadyExists":
            code = "ObjectAlreadyExists"
        return super().failure(status, code)


class COSHandler(Handler):
    root = ""
    protocol = "cos"


class TOSHandler(Handler):
    root = ""
    protocol = "tos"

    def failure(self, status, code):
        return self.respond(
            status, json.dumps({"Code": code, "Message": "fixture"}).encode()
        )

    def list_objects(self, q):
        prefix = q["prefix"][0]
        limit = int(q["max-keys"][0])
        marker = q.get("continuation-token", [""])[0]
        keys = sorted(
            k
            for k in self.server.objects
            if k.startswith(prefix)
            and k > marker
            and ("delimiter" not in q or "/" not in k[len(prefix) :])
        )
        more = len(keys) > limit
        keys = keys[:limit]
        self.respond(
            200,
            json.dumps(
                {
                    "Name": BUCKET,
                    "Prefix": prefix,
                    "IsTruncated": more,
                    "NextContinuationToken": keys[-1] if more else "",
                    "Contents": [
                        {"Key": k, "Size": len(self.server.objects[k])} for k in keys
                    ],
                }
            ).encode(),
        )


class BOSHandler(Handler):
    root = ""
    protocol = "bce"

    def failure(self, status, code):
        if code == "FileAlreadyExists":
            code = "ObjectAlreadyExists"
        return self.respond(
            status,
            json.dumps(
                {"code": code, "message": "fixture", "requestId": "local"}
            ).encode(),
        )

    def list_objects(self, q):
        prefix = q["prefix"][0]
        limit = int(q["maxKeys"][0])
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
        self.respond(
            200,
            json.dumps(
                {
                    "name": BUCKET,
                    "prefix": prefix,
                    "isTruncated": more,
                    "nextMarker": keys[-1] if more else "",
                    "contents": [
                        {"key": k, "size": len(self.server.objects[k])} for k in keys
                    ],
                }
            ).encode(),
        )


class Fixture(ThreadingHTTPServer):
    request_queue_size = 128


def oss_client(endpoint, version):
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
    from extensions.storage.aliyun_oss_storage import AliyunOssStorage

    return AliyunOssStorage()


def tos_client(endpoint):
    os.environ.update(
        STORAGE_TYPE="volcengine-tos",
        VOLCENGINE_TOS_BUCKET_NAME=BUCKET,
        VOLCENGINE_TOS_ENDPOINT=endpoint,
        VOLCENGINE_TOS_ACCESS_KEY="local",
        VOLCENGINE_TOS_SECRET_KEY="test-only",
        VOLCENGINE_TOS_REGION="cn-beijing",
    )
    from extensions.storage.volcengine_tos_storage import VolcengineTosStorage

    return VolcengineTosStorage()


def bos_client(endpoint):
    os.environ.update(
        STORAGE_TYPE="baidu-obs",
        BAIDU_OBS_BUCKET_NAME=BUCKET,
        BAIDU_OBS_ENDPOINT=endpoint,
        BAIDU_OBS_ACCESS_KEY="local",
        BAIDU_OBS_SECRET_KEY="test-only",
    )
    from extensions.storage.baidu_obs_storage import BaiduObsStorage

    return BaiduObsStorage()


def cos_client(endpoint):
    os.environ.update(
        STORAGE_TYPE="tencent-cos",
        TENCENT_COS_BUCKET_NAME=BUCKET,
        TENCENT_COS_CUSTOM_DOMAIN=urlsplit(endpoint).netloc,
        TENCENT_COS_SECRET_ID="local",
        TENCENT_COS_SECRET_KEY="test-only",
        TENCENT_COS_SCHEME="http",
    )
    from extensions.storage.tencent_cos_storage import TencentCosStorage

    return TencentCosStorage()


def obs_client(endpoint):
    os.environ.update(
        STORAGE_TYPE="huawei-obs",
        HUAWEI_OBS_BUCKET_NAME=BUCKET,
        HUAWEI_OBS_SERVER=endpoint,
        HUAWEI_OBS_ACCESS_KEY="local",
        HUAWEI_OBS_SECRET_KEY="test-only",
        HUAWEI_OBS_PATH_STYLE="true",
    )
    from extensions.storage.huawei_obs_storage import HuaweiObsStorage

    return HuaweiObsStorage()


def verify(api: Path, version: str):
    handler, auth, test_name = {
        "v1": (Handler, "OSS ", "Aliyun"),
        "v4": (Handler, "OSS4-HMAC-SHA256 ", "Aliyun"),
        "obs": (OBSHandler, ("AWS ", "OBS "), "OBS"),
        "cos": (COSHandler, "q-sign-algorithm=", "COS"),
        "tos": (TOSHandler, "TOS4-HMAC-SHA256 ", "TOS"),
        "bos": (BOSHandler, "bce-auth-v1/", "BOS"),
    }[version]
    os.environ.update(no_proxy="*", NO_PROXY="*")
    resolve = socket.getaddrinfo

    def local(host, *args, **kwargs):
        if host not in ("127.0.0.1", BUCKET + ".127.0.0.1"):
            raise RuntimeError("only loopback storage is allowed")
        return resolve("127.0.0.1", *args, **kwargs)

    sys.path.insert(0, str(api.resolve()))
    with (
        Fixture(("127.0.0.1", 0), handler) as server,
        patch.object(socket, "getaddrinfo", local),
    ):
        server.objects = {}
        server.mutex = Lock()
        server.auth = auth
        Thread(target=server.serve_forever, daemon=True).start()
        endpoint = f"http://127.0.0.1:{server.server_port}"
        if version == "obs":
            source = obs_client(endpoint)
        elif version == "cos":
            source = cos_client(endpoint)
        elif version == "bos":
            source = bos_client(endpoint)
        elif version == "tos":
            source = tos_client(endpoint)
        else:
            source = oss_client(endpoint, version)
        assert source.bucket_name == BUCKET
        source.save(OBJECT, b"from python")
        assert server.objects[handler.root + OBJECT] == b"from python"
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
                f"^Test{test_name}StorageInterop$",
                "./internal/platform/blob",
            ],
            check=True,
        )
        assert source.load_once(OBJECT) == b"from go"
        assert (
            b"".join(source.load_stream("privkeys/test/private.pem"))
            == b"test-only data"
        )
        if version == "bos":
            # 1.21.1 pins bce-python-sdk 0.9.79. Its allowlist drops the
            # no-overwrite header. Reproduce that bug on a disposable key only.
            probe = "test/legacy-condition"
            source.save(probe, b"old")
            assert source.save_if_absent(probe, b"unexpected")
            assert source.load_once(probe) == b"unexpected"
            print("Confirmed legacy BOS overwrite on disposable probe")
        elif version not in ("cos", "obs"):
            assert not source.save_if_absent(OBJECT, b"unexpected")
        assert source.load_once(OBJECT) == b"from go"
        print(test_name, version, "round trip passed")
        server.shutdown()


if __name__ == "__main__":
    verify(Path(sys.argv[1]), sys.argv[2])
