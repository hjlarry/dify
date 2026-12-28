"""Verify recorded admissions and synthetic converter output against the local 1.21.1 API.

Runs in-process with no deployed app, credentials, model calls or external database.
"""

import json
import os
import sys
from importlib.metadata import distribution
from io import BytesIO
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from golden_runner import (
    FIXTURES_DIR,
    check_canonical,
    check_case,
    compare,
    read_events,
    require,
)
from verify_slice import FIXTURE_ENV, load_plan

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "api"))


def check_http() -> None:
    from controllers.console import bp as console
    from controllers.console import wraps
    from controllers.service_api import bp as service
    from controllers.trigger import bp as trigger
    from controllers.web import bp as web
    from core.app.apps.base_app_generator import BaseAppGenerator
    from core.db.session_factory import configure_session_factory
    from dify_app import DifyApp
    from extensions import ext_login
    from extensions.application_services.system import build_feature_queries
    from libs.helper import compact_generate_response
    from services.feature_service_gateway import FeatureServiceGateway
    from sqlalchemy import create_engine

    configure_session_factory(create_engine("sqlite://"))
    app = DifyApp("reference")
    app.testing = True
    app.extensions["application_services"] = SimpleNamespace(
        feature_queries=build_feature_queries(FeatureServiceGateway())
    )
    ext_login.init_app(app)
    for blueprint in (console, service, trigger, web):
        app.register_blueprint(blueprint)
    client = app.test_client()
    # Model an initialized installation with password login enabled.
    with (
        patch.object(wraps, "_is_setup_completed", return_value=True),
        patch.object(
            wraps.SystemFeatureService,
            "is_email_password_login_enabled",
            return_value=True,
        ),
    ):
        for path in sorted(FIXTURES_DIR.glob("S*_admission.json")):
            for case in json.loads(path.read_bytes())["cases"]:
                check_case(case, record=False)
                name = case["name"]
                response = client.open(
                    case["path"],
                    method=case.get("method", "GET"),
                    json=case.get("body"),
                )
                compare(response.status_code, case["expect_status"], name)
                compare(response.get_json(), case["expect_body"], name)
                if case.get("canonical_json"):
                    check_canonical(response.data, case["expect_body"])
                for key, value in case["expect_headers"].items():
                    require(
                        response.headers.getlist(key) == [value],
                        f"{name}: unexpected {key}",
                    )
                print(f"[reference] {name} OK")

    with app.test_request_context():
        for name, events in service_streams():
            path = FIXTURES_DIR.parent / "streams" / f"{name}.json"
            stream = BaseAppGenerator.convert_to_event_stream(events)
            with compact_generate_response(stream) as response:
                require(response.mimetype == "text/event-stream", f"{name}: unexpected content type")
                require(response.cache_control.no_cache, f"{name}: missing no-cache")
                require(response.headers.get("X-Accel-Buffering") == "no", f"{name}: buffering enabled")
                body = response.get_data()
                require(body.count(b"event: ping\n\n") == 1, f"{name}: expected one heartbeat")
                read_events(BytesIO(body), set(), json.loads(path.read_bytes()))
            print(f"[reference] {name} SSE OK")


def service_streams():
    from core.app.apps.chat.generate_response_converter import (
        ChatAppGenerateResponseConverter,
    )
    from core.app.apps.workflow.generate_response_converter import (
        WorkflowAppGenerateResponseConverter,
    )
    from core.app.entities import task_entities as events
    from core.app.entities.app_invoke_entities import InvokeFrom

    # Synthetic domain events, serialized by the same converters as published apps.
    task, run, message, created = "task-1", "run-1", "message-1", 1700000000
    workflow = [
        events.WorkflowStartStreamResponse(
            task_id=task,
            workflow_run_id=run,
            data=events.WorkflowStartStreamResponse.Data(
                id=run,
                workflow_id="workflow-1",
                inputs={"query": "hello"},
                created_at=created,
            ),
        ),
        events.PingStreamResponse(task_id=task),
        events.TextChunkStreamResponse(
            task_id=task,
            data=events.TextChunkStreamResponse.Data(text="你好\n", from_variable_selector=["llm", "text"]),
        ),
        events.WorkflowFinishStreamResponse(
            task_id=task,
            workflow_run_id=run,
            data=events.WorkflowFinishStreamResponse.Data(
                id=run,
                workflow_id="workflow-1",
                status="succeeded",
                outputs={"text": "你好\n"},
                elapsed_time=0.25,
                total_tokens=5,
                total_steps=3,
                created_at=created,
                finished_at=created + 1,
            ),
        ),
    ]
    chat = [
        events.MessageStreamResponse(task_id=task, id=message, answer="你好\n"),
        events.PingStreamResponse(task_id=task),
        events.MessageEndStreamResponse(task_id=task, id=message, metadata={"usage": {"total_tokens": 5}}),
    ]
    yield (
        "workflow",
        WorkflowAppGenerateResponseConverter.convert(
            (events.WorkflowAppStreamResponse(workflow_run_id=run, stream_response=e) for e in workflow),
            InvokeFrom.SERVICE_API,
        ),
    )
    yield (
        "chat",
        ChatAppGenerateResponseConverter.convert(
            (
                events.ChatbotAppStreamResponse(
                    conversation_id="conversation-1", message_id=message, created_at=created, stream_response=e
                )
                for e in chat
            ),
            InvokeFrom.SERVICE_API,
        ),
    )


def main() -> None:
    os.environ.update(FIXTURE_ENV)
    from configs import dify_config

    plan = load_plan()
    require(dify_config.project.version == plan["baseline"], f"expected Dify {plan['baseline']}")
    graphon = distribution("graphon")
    require(
        graphon.version == plan["graphon_version"], f"expected Graphon {plan['graphon_version']}, got {graphon.version}"
    )
    root = Path(__file__).resolve().parents[2]
    for task in plan["slices"]:
        for ref in task["references"]:
            path = graphon.locate_file(ref) if ref.startswith("graphon/") else root / ref
            require(path.exists(), f"missing reference: {ref}")
    print(f"[reference] Dify {plan['baseline']}, Graphon {graphon.version} and source paths OK")
    check_http()


if __name__ == "__main__":
    main()
