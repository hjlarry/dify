"""Cross-read an isolated container with the Dify 1.21.1 Azure driver and Go."""

import os
import sys
import subprocess
import uuid
from pathlib import Path
from unittest.mock import MagicMock, patch
from urllib.parse import urlsplit


def verify(api: Path):
    endpoint = os.environ["AZURE_BLOB_ACCOUNT_URL"]
    parsed = urlsplit(endpoint)
    if parsed.hostname != "127.0.0.1" or parsed.scheme != "http":
        raise RuntimeError("Use disposable loopback Azurite")
    container = "test-" + uuid.uuid4().hex
    os.environ.update(STORAGE_TYPE="azure-blob", AZURE_BLOB_CONTAINER_NAME=container)
    sys.path.insert(0, str(api.resolve()))
    from azure.storage.blob import BlobServiceClient
    from extensions.storage import azure_blob_storage as legacy

    with BlobServiceClient(
        account_url=endpoint, credential=os.environ["AZURE_BLOB_ACCOUNT_KEY"]
    ) as client:
        client.create_container(container)
        try:
            with patch.object(legacy, "redis_client", MagicMock()) as cache:
                cache.get.return_value = None
                source = legacy.AzureBlobStorage()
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
                        "^TestAzureStorageInterop$",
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
                print("Azure round trip passed")
        finally:
            client.delete_container(container)


if __name__ == "__main__":
    verify(Path(sys.argv[1]))
