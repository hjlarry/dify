"""Cross-read a disposable local bucket using Dify 1.21.1 and Go."""

import os
import subprocess
import sys
import uuid
from pathlib import Path
from urllib.parse import urlsplit


def verify(api: Path):
    parsed = urlsplit(os.environ["STORAGE_EMULATOR_HOST"])
    if parsed.hostname != "127.0.0.1" or parsed.scheme != "http":
        raise RuntimeError("Use disposable loopback fake-gcs-server")
    bucket = "interop-" + uuid.uuid4().hex
    os.environ.update(
        STORAGE_TYPE="google-storage",
        GOOGLE_STORAGE_BUCKET_NAME=bucket,
        GOOGLE_STORAGE_SERVICE_ACCOUNT_JSON_BASE64="",
        GOOGLE_CLOUD_PROJECT="dify-test",
    )
    sys.path.insert(0, str(api.resolve()))
    from extensions.storage.google_cloud_storage import GoogleCloudStorage

    source = GoogleCloudStorage()
    assert source.bucket_name == bucket
    created = source.client.create_bucket(bucket)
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
                "^TestGoogleStorageInterop$",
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
        print("Google round trip passed")
    finally:
        created.delete(force=True)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
