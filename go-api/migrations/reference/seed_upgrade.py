"""Create synthetic upgrade inputs in a dedicated, freshly migrated 1.21.1 database.

Run with the pinned API's Python environment and -I. No HTTP listener,
Celery worker or scheduler is started. The output contains disposable keys.
"""

import argparse
import base64
import ipaddress
import json
import os
import re
import sys
import time
from pathlib import Path


def configure() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("api", type=Path)
    parser.add_argument("package", type=Path)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    if args.output.exists() or not args.package.is_file() or not (args.api / "app_factory.py").is_file():
        parser.error("need a reference API, signed package and unused output file")
    host = os.environ["DB_HOST"]
    name = os.environ["DB_DATABASE"]
    if not ipaddress.ip_address(host).is_private or not re.fullmatch(r"go_before_[a-z0-9_]+", name):
        parser.error("use a private PostgreSQL address and a go_before_* disposable database")
    blobs = Path(os.environ["OPENDAL_FS_ROOT"])
    if not blobs.is_absolute() or blobs.name != name or blobs.exists():
        parser.error("use an unused absolute storage path ending in the database name")
    for key in ("DB_USERNAME", "DB_PASSWORD", "SECRET_KEY", "PLUGIN_DAEMON_KEY"):
        if not os.environ.get(key):
            parser.error(f"{key} is required")

    def local_only(event, values):
        if event == "socket.connect":
            address = values[1]
            if not isinstance(address, tuple) or address[:2] not in allowed:
                raise RuntimeError("only isolated fixture services may be contacted")

    allowed = {(host, int(os.environ.get("DB_PORT", "5432")))}
    allowed.update(("127.0.0.1", port) for port in (55993, 55994, 55996))
    sys.addaudithook(local_only)
    sys.path.insert(0, str(args.api.resolve()))
    os.environ.update(
        DB_TYPE="postgresql",
        DB_EXTRAS="",
        STORAGE_TYPE="opendal",
        OPENDAL_SCHEME="fs",
        DISABLE_TELEMETRY="true",
        ENTERPRISE_TELEMETRY_ENABLED="false",
        FLASK_SKIP_DOTENV="1",
        CELERY_BROKER_URL="redis://127.0.0.1:55993/10",
        REDIS_HOST="127.0.0.1",
        REDIS_PORT="55993",
        REDIS_DB="8",
        LOG_LEVEL="ERROR",
        EDITION="SELF_HOSTED",
        MARKETPLACE_ENABLED="false",
        ENABLE_COLLABORATION_MODE="false",
        PLUGIN_DAEMON_URL="http://127.0.0.1:55994",
        KEYWORD_DATA_SOURCE_TYPE="database",
        ENABLE_EMAIL_PASSWORD_LOGIN="true",
        ALLOW_REGISTER="true",
    )
    blobs.mkdir(mode=0o700)
    return args


def main() -> None:
    args = configure()
    from app_factory import create_app
    from extensions.ext_database import db
    from sqlalchemy import text
    from tasks.document_indexing_task import document_indexing_task

    _, app = create_app()
    with app.app_context():
        url = db.engine.url
        if url.host != os.environ["DB_HOST"] or url.database != os.environ["DB_DATABASE"]:
            raise RuntimeError("database mismatch")
        revision = db.session.execute(text("SELECT version_num FROM alembic_version")).scalar_one()
        if revision != "2c85aed4013a" or db.session.execute(text("SELECT count(*) FROM accounts")).scalar_one():
            raise RuntimeError("need pristine 1.21.1 storage")
    client = app.test_client()

    def call(method, path, body=None, files=None):
        headers = {}
        if csrf := client.get_cookie("csrf_token"):
            headers["X-CSRF-Token"] = csrf.value
        response = client.open(
            "/console/api/" + path,
            method=method,
            headers=headers,
            json=body,
            data=files,
        )
        if response.status_code // 100 != 2:
            raise RuntimeError(f"{method} {path} returned {response.status_code}")
        return response.get_json()

    email = "owner@example.com"
    password = "Dify2026Test!"
    if call("GET", "setup")["step"] != "not_started":
        raise RuntimeError("need fresh setup")
    call(
        "POST",
        "setup",
        {"email": email, "password": password, "name": "Workspace Owner", "language": "en-US"},
    )
    call(
        "POST",
        "login",
        {
            "email": email,
            "password": base64.b64encode(password.encode()).decode(),
            "language": "en-US",
        },
    )
    tenant = next(ws["id"] for ws in call("GET", "workspaces")["workspaces"] if ws["current"])
    ws = "workspaces/current/"
    provider = "langgenius/ollama/ollama"
    with args.package.open("rb") as pkg:
        uploaded = call("POST", ws + "plugin/upload/pkg", files={"pkg": (pkg, "ollama.difypkg")})
    install = call(
        "POST",
        ws + "plugin/install/pkg",
        {"plugin_unique_identifiers": [uploaded["unique_identifier"]]},
    )
    if not install.get("all_installed"):
        for _ in range(180):
            status = call("GET", ws + "plugin/tasks/" + install["task_id"])["task"]["status"]
            if status == "success":
                break
            if status in ("failed", "error"):
                raise RuntimeError("plugin installation failed")
            time.sleep(1)
        else:
            raise RuntimeError("plugin installation timed out")

    settings = []
    for name, model_type in (
        ("dify-local-chat", "llm"),
        ("dify-local-embed", "text-embedding"),
    ):
        values = {
            "api_key": "local-acceptance-key",
            "mode": "chat",
            "base_url": "http://127.0.0.1:55996",
            "max_tokens": "4096",
            "context_size": "4096",
            "vision_support": "false",
            "function_call_support": "false",
            "enable_request_metadata": "disabled",
        }
        settings.append({"provider": provider, "model": name, "model_type": model_type})
        call(
            "POST",
            ws + "model-providers/" + provider + "/models/credentials",
            {"model": name, "model_type": model_type, "credentials": values},
        )
    call("POST", ws + "default-model", {"model_settings": settings})

    app_id = call(
        "POST",
        "apps",
        {
            "name": "Upgraded workflow",
            "mode": "workflow",
            "icon_type": "emoji",
            "icon": "🐳",
            "icon_background": "#D5F5F6",
        },
    )["id"]
    path = "apps/" + app_id + "/"
    approval = json.loads(Path(__file__).with_name("approval.json").read_text())
    draft = call("POST", path + "workflows/draft", approval)
    call("POST", path + "workflows/publish", {})
    app_key = call("POST", path + "api-keys", {})["token"]
    paused = client.post(
        "/v1/workflows/run",
        headers={"Authorization": "Bearer " + app_key},
        json={"inputs": {}, "response_mode": "blocking", "user": "upgrade-reviewer"},
    )
    if paused.status_code != 200 or paused.get_json()["data"]["status"] != "paused":
        raise RuntimeError("expected the original workflow to pause for approval")
    run = paused.get_json()
    (reason,) = run["data"]["reasons"]
    if reason["form_version"] != "1" or not reason["form_token"]:
        raise RuntimeError("expected a 1.21.1 human input form")

    # Resume must use the original version even after a different graph is published.
    current = json.loads(Path(__file__).with_name("workflow.json").read_text())
    call("POST", path + "workflows/draft", {**current, "hash": draft["hash"]})
    call("POST", path + "workflows/publish", {})
    ds = call(
        "POST",
        "datasets",
        {"name": "Preexisting legacy", "indexing_technique": "economy"},
    )["id"]
    key = call("POST", "datasets/api-keys", {})["token"]

    def import_doc(name, content):
        result = client.post(
            "/v1/datasets/" + ds + "/document/create-by-text",
            headers={"Authorization": "Bearer " + key},
            json={
                "name": name,
                "text": content,
                "indexing_technique": "economy",
                "process_rule": {"mode": "automatic"},
            },
        )
        if result.status_code != 200:
            raise RuntimeError(f"document creation returned {result.status_code}")
        return result.get_json()["document"]["id"]

    doc = import_doc(
        "Cutover document",
        "The preexisting legacy penguin colony is next to the fjord.",
    )
    with app.app_context():
        document_indexing_task.run(ds, [doc])
    pending = import_doc("Pending import", "The pending walrus expedition will study coastal habitats.")
    with app.app_context():
        statuses = dict(db.session.execute(text("SELECT id::text, indexing_status FROM documents")).all())
        if statuses != {doc: "completed", pending: "waiting"}:
            raise RuntimeError("expected one indexed document and one waiting document")
        segment = db.session.execute(text("SELECT id::text FROM document_segments")).scalar_one()
    manifest = {
        "tenant": tenant,
        "app": app_id,
        "appKey": app_key,
        "pause": {
            "run": run["workflow_run_id"],
            "workflow": run["data"]["workflow_id"],
            "task": run["task_id"],
            "token": reason["form_token"],
        },
        "dataset": ds,
        "datasetKey": key,
        "completed": doc,
        "pending": pending,
        "originalSegment": segment,
    }
    with os.fdopen(os.open(args.output, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as f:
        json.dump(manifest, f)
    print("Created synthetic 1.21.1 upgrade inputs")


if __name__ == "__main__":
    main()
