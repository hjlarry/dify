"""Exercise the Dify 1.21.1 OCI adapter on a disposable loopback S3 service."""

import os
import subprocess
import sys
import uuid
from pathlib import Path
from urllib.parse import urlsplit


def verify(api: Path):
    endpoint = os.environ["OCI_ENDPOINT"]
    parsed = urlsplit(endpoint)
    if parsed.hostname != "127.0.0.1" or parsed.scheme != "http":
        raise RuntimeError("Use disposable loopback S3")
    bucket = "interop-" + uuid.uuid4().hex
    os.environ.update(
        STORAGE_TYPE="oci-storage", OCI_BUCKET_NAME=bucket, OCI_REGION="us-east-1"
    )
    sys.path.insert(0, str(api.resolve()))
    from extensions.storage.oracle_oci_storage import OracleOCIStorage

    source = OracleOCIStorage()
    client = source.client
    assert source.bucket_name == bucket and client.meta.endpoint_url == endpoint
    client.create_bucket(Bucket=bucket)
    try:
        key = "upload_files/tenant/原件 + %.txt"
        source.save(key, b"from python")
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
                "^TestOCIStorageInterop$",
                "./internal/platform/blob",
            ],
            check=True,
        )
        assert source.load_once(key) == b"from go"
        assert (
            b"".join(source.load_stream("privkeys/test/private.pem"))
            == b"test-only data"
        )
        assert not source.save_if_absent(key, b"unexpected")
        print("OCI compatibility round trip passed")
    finally:
        for obj in client.list_objects_v2(Bucket=bucket).get("Contents", []):
            client.delete_object(Bucket=bucket, Key=obj["Key"])
        client.delete_bucket(Bucket=bucket)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
