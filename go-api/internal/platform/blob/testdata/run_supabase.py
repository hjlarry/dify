"""Check the pinned Supabase client against a disposable loopback Storage API."""

import os
import subprocess
import sys
import uuid
from pathlib import Path
from urllib.parse import urlsplit


def verify(api: Path):
    u = urlsplit(os.environ["SUPABASE_URL"])
    if u.hostname != "127.0.0.1" or u.scheme != "http" or u.username:
        raise RuntimeError("use disposable loopback Supabase")
    bucket = "dify-" + uuid.uuid4().hex
    os.environ.update(STORAGE_TYPE="supabase", SUPABASE_BUCKET_NAME=bucket)
    sys.path.insert(0, str(api.resolve()))
    from extensions.storage.supabase_storage import SupabaseStorage

    source = SupabaseStorage()
    assert source.bucket_name == bucket
    try:
        key = "upload_files/tenant/7f19e9ec-5256-4fa7-93dc-8f5489e5b13e.txt"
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
                "^TestSupabaseStorageInterop$",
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
        assert source.load_once(key) == b"from go"
        print("Supabase round trip passed")
    finally:
        for item in source.client.storage.list_buckets():
            if item.name in {bucket, bucket + "-fresh"}:
                source.client.storage.empty_bucket(item.name)
                source.client.storage.delete_bucket(item.name)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
