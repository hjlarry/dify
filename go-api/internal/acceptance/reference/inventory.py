"""Reproduce the 1.21.1 HTTP, Celery and operator command inventory offline in the pinned API environment."""

import argparse
import ast
import contextlib
import importlib
import json
import os
import re
import sys
import tempfile
import tomllib
import types
from pathlib import Path


def declared_tasks(api: Path) -> set[tuple[str, str]]:
    declarations = set()
    for root in ("tasks", "schedule"):
        for path in (api / root).rglob("*.py"):
            module = ".".join(path.relative_to(api).with_suffix("").parts)
            for node in ast.walk(ast.parse(path.read_text())):
                if isinstance(node, ast.FunctionDef | ast.AsyncFunctionDef):
                    for dec in node.decorator_list:
                        decorator = dec.func if isinstance(dec, ast.Call) else dec
                        if ast.unparse(decorator).split(".")[-1] in {"task", "shared_task"}:
                            declarations.add((module, node.name))
    return declarations


def builtin_tools() -> dict[str, dict]:
    """Project bundled declarations independently from tenant-installed plugins."""
    from core.tools.tool_manager import ToolManager

    providers = {}
    for provider in ToolManager.list_hardcoded_providers():
        identity = provider.entity.identity
        if identity.name not in {"audio", "code", "time", "webscraper"}:
            continue
        tools = [tool.entity.model_dump(mode="json") for tool in provider.get_tools()]
        providers[identity.name] = {
            "identity": identity.model_dump(mode="json"),
            "tools": sorted(tools, key=lambda t: t["identity"]["name"]),
        }
    return providers


def retained_fields(item: dict) -> None:
    # Keep model inference modes (chat/completion) and provider scopes intact.
    choices = item.get("enum", [])
    if "external_data_tool" in choices:
        item["enum"] = [v for v in choices if v != "external_data_tool"]
    if "workflow" in choices and "chat" in choices:
        item["enum"] = [v for v in choices if v not in {"completion", "channel", "rag-pipeline"}]
    for union in ("anyOf", "oneOf"):
        if union in item:
            item[union] = [
                member for member in item[union]
                if "external_data_tool" not in member.get("properties", {}) and member.get("$ref") not in {
                    "#/components/schemas/AppExternalDataInputPayload",
                    "#/components/schemas/AppExternalDataToolFormResponse",
                }
            ]


def retained_models(schemas: dict) -> None:
    for name, schema in schemas.items():
        fields = schema.get("properties", {})
        removed = {
            "api_based_extension_id", "external_data_tools", "more_like_this", "load_balancing",
            "has_invalid_load_balancing_configs", "load_balancing_enabled",
        }
        if name == "MessageDetailResponse":
            removed.update(("annotation", "annotation_hit_history"))
        if name == "WorkflowAppLogPartialResponse":
            removed.add("evaluation")
        if name in {"AgentAppFeaturesPayload", "AppModelConfigPayload", "WorkflowFeaturesConfigPayload"}:
            removed.update(("speech_to_text", "text_to_speech"))
        if name == "ModelSettingsPutPayload":
            schema["required"] = sorted(set(schema.get("required", [])) | {"enabled"})
        for key in removed:
            fields.pop(key, None)
        if "required" in schema:
            schema["required"] = [key for key in schema["required"] if key not in removed]
        for key in {"annotation_reply", "speech_to_text", "text_to_speech"} & fields.keys():
            fields[key] = {"type": "object", "properties": {"enabled": {"const": False}}}


def export_documents(app, target: Path) -> None:
    """Build the public descriptions from the release's actual route registrations."""
    allowed = {tuple(pair) for pair in json.load(sys.stdin)}
    target.mkdir(exist_ok=True, parents=True)
    for rule in app.url_map.iter_rules():
        if not rule.rule.endswith("/openapi.json"):
            continue
        with app.test_request_context(rule.rule):
            response = app.full_dispatch_request()
            if response.status_code != 200:
                raise RuntimeError(f"Unable to describe {rule.rule}")
            doc = response.get_json()
        prefix = doc.get("servers", [{"url": ""}])[0]["url"]
        for path, item in list(doc["paths"].items()):
            for method in list(item):
                if method != "parameters" and (method.upper(), prefix + path) not in allowed:
                    del item[method]
            if not item.keys() - {"parameters"}:
                del doc["paths"][path]
        # Some retained requests share their schema with retired features.
        schemas = doc["components"].pop("schemas")
        retained_models(schemas)
        reachable = doc["components"]["schemas"] = {}
        pending = [doc]
        while pending:
            item = pending.pop()
            if isinstance(item, list):
                pending.extend(item)
            elif isinstance(item, dict):
                retained_fields(item)
                ref = item.get("$ref", "")
                if isinstance(ref, str) and ref.startswith("#/components/schemas/"):
                    key = ref.removeprefix("#/components/schemas/")
                    if key not in reachable:
                        reachable[key] = schemas[key]
                        pending.append(schemas[key])
                pending.extend(item.values())
        name = rule.rule.removesuffix("/openapi.json").strip("/").replace("/", "_")
        (target / f"{name}.json").write_text(json.dumps(doc, sort_keys=True, ensure_ascii=False, separators=(",", ":")) + "\n")


def space_operations() -> dict:
    """Authorization, resource and transport contract for KnowledgeFS product calls."""
    from services.knowledge_fs.product_operations import (
        KNOWLEDGE_FS_PRODUCT_OPERATIONS,
        KnowledgeFSOperation,
        is_operation_ready,
    )
    from services.knowledge_fs_capability import KNOWLEDGE_FS_CAPABILITY_OPERATIONS

    result = {}
    for name, op in KNOWLEDGE_FS_PRODUCT_OPERATIONS.items():
        if not is_operation_ready(KnowledgeFSOperation(name)):
            continue
        cap = KNOWLEDGE_FS_CAPABILITY_OPERATIONS[op.capability_operation_id]
        assert (op.method.value, op.kfs_path, op.resource_resolver.value) == (cap.method, cap.path, cap.resource_type)
        callers = sorted(set(cap.allowed_caller_kinds) & {"interactive", "service"})
        if callers:
            result[name] = {
                "method": cap.method,
                "path": cap.path,
                "resource": cap.resource_type,
                "operation": op.capability_operation_id,
                "permission": op.permission.value,
                "action": cap.action,
                "callers": callers,
                "transport": op.transport.value,
                "max_request": op.max_request_bytes,
                "max_response": op.max_response_bytes,
            }
    return result


def space_models() -> dict:
    """Keep the product-facing KnowledgeFS shapes, independent of the external engine."""
    from pydantic import AliasChoices, BaseModel
    from pydantic.json_schema import models_json_schema
    from controllers.console.knowledge_fs import document_detail
    from controllers.console.knowledge_fs import documents as console_documents
    from controllers.console.knowledge_fs import quality, retrieval, source_imports, space_overview, tidy, uploads
    from fields.base import ResponseModel
    from fields.knowledge_fs import common, documents, sources
    from services.knowledge_fs import product_dto as dto
    from services.knowledge_fs.document_detail import adapters as document_adapter
    from services.knowledge_fs.space_overview import adapters as overview_adapter
    from services.knowledge_fs.remote_replies import ITEMS_OR_DATA, either_spelling

    models = {
        name: cls
        for module in (common, documents, sources, source_imports, dto)
        for name, cls in vars(module).items()
        if name.startswith("KnowledgeFS") and isinstance(cls, type) and issubclass(cls, BaseModel)
        and (module is not source_imports or name.startswith("KnowledgeFSAsync"))
    }
    # The Console defines additional commands, including logical-document
    # bulk deletion which accepts revision zero unlike asset deletion.
    models.update({
        name: cls
        for module in (console_documents, uploads, quality, space_overview, tidy, retrieval)
        for name, cls in vars(module).items()
        if name.startswith("KnowledgeFS") and name not in models
        and isinstance(cls, type) and issubclass(cls, BaseModel)
        and cls.__module__ == module.__name__
        and cls is not console_documents.KnowledgeFSBulkDocumentAvailabilityResponse
    })
    # File references are private. Validate the remote schema separately
    # from the Console manifest which contains only authorized asset URLs.
    for model in (
        document_adapter._MultimodalManifestReply,
        document_adapter._MultimodalItemReply,
        document_adapter._AssetReferenceReply,
        document_adapter._StoredFileReply,
        overview_adapter._BaseStatsReply,
        overview_adapter._CurrentStatsReply,
        overview_adapter._StatsWindowReply,
        document_detail.KnowledgeFSDocumentMultimodalManifestResponse,
        document_detail.KnowledgeFSDocumentMultimodalItemResponse,
        document_detail.KnowledgeFSDocumentMultimodalAssetQuery,
    ):
        models[model.__name__] = model
    _, spec = models_json_schema([(model, "validation") for model in models.values()], by_alias=False)
    # Reuse the product DTO for logical documents in bulk results. Importing
    # both Python classes in a single schema would create two conflicting refs.
    bulk = console_documents.KnowledgeFSBulkDocumentAvailabilityResponse
    definition = bulk.model_json_schema(by_alias=False)
    definition.pop("$defs")
    models[bulk.__name__] = bulk
    spec["$defs"][bulk.__name__] = definition
    # This is an already-decoded JSON payload. Don't recurse into user metadata.
    spec["$defs"]["JsonValue"] = {}
    # RE2 caps nested repeat counts. Each UUID takes 36 characters plus
    # a separator, so maxLength already enforces the same 100-item bound.
    ids = spec["$defs"]["KnowledgeFSBackgroundTaskListQuery"]["properties"]["task_ids"]["anyOf"][0]
    assert ids["maxLength"] == 100 * 37 - 1 and ids["pattern"].endswith("){0,99}$")
    ids["pattern"] = ids["pattern"].removesuffix("{0,99}$") + "*$"
    # by_alias=False describes the public response. Preserve the accepted wire names separately.
    for name, definition in spec["$defs"].items():
        for key, prop in definition.get("properties", {}).items():
            model = models[name]
            field = model.model_fields[key]
            alias = field.validation_alias
            if model.__module__ in (quality.__name__, space_overview.__name__) and issubclass(model, ResponseModel):
                if key == "data":
                    alias = ITEMS_OR_DATA
                elif key == "added_last_7d":
                    alias = AliasChoices(key, "addedLast7d")
                elif key == "question" and name == "KnowledgeFSBadCaseResponse":
                    alias = AliasChoices("question", "query")
                elif "_" in key:
                    alias = either_spelling(key)
            if field.exclude_if and key == "query_images":
                assert field.exclude_if([]) and not field.exclude_if([{}])
                prop["x-omit-empty"] = True
            if model.__module__ in (console_documents.__name__, uploads.__name__) and name.endswith("Response") and "_" in key:
                alias = either_spelling(key)
            if field.default_factory in (list, dict):
                prop["default"] = field.default_factory()
            if field.serialization_alias:
                prop["x-serialized"] = field.serialization_alias
            if isinstance(alias, AliasChoices):
                assert all(isinstance(k, str) for k in alias.choices)
                prop["x-wire-names"] = alias.choices
            elif isinstance(alias, str):
                prop["x-wire-names"] = [alias]
                if model.model_config.get("validate_by_name") and key != alias:
                    prop["x-wire-names"].append(key)
    return spec


def command_rows(name, command):
    import click

    group = isinstance(command, click.Group)
    params = []
    for param in command.params:
        names = [*param.opts, *param.secondary_opts]
        params.append(
            {
                "name": param.name,
                "args": names,
                "kind": "flag" if getattr(param, "is_flag", False) else param.param_type_name,
                "required": param.required,
                "multiple": param.multiple,
                "nargs": param.nargs,
                "prompt": bool(getattr(param, "prompt", False)),
            }
        )
    callback = command.callback
    yield (
        name,
        "group" if group else "command",
        f"{callback.__module__}.{callback.__qualname__}",
        json.dumps(params, sort_keys=True, separators=(",", ":")),
    )
    if group:
        for subcommand, child in command.commands.items():
            yield from command_rows(f"{name} {subcommand}", child)


def catalog(api: Path, documentation: Path | None = None) -> dict[str, list[tuple[str, ...]]]:
    from core.db.session_factory import configure_session_factory
    from sqlalchemy import create_engine

    configure_session_factory(create_engine("sqlite://"))
    from configs import dify_config
    from dify_app import DifyApp
    from extensions import ext_app_metrics, ext_blueprints, ext_celery, ext_commands, ext_fastopenapi

    app = DifyApp("reference")
    app.testing = True
    ext_app_metrics.init_app(app)
    ext_blueprints.init_app(app)
    ext_fastopenapi.init_app(app)
    if documentation:
        export_documents(app, documentation)
        return {}
    from controllers.openapi._catalog import build_catalog

    # Only the implemented subset ships. Validate every field, including
    # the invocation examples, not just method and path.
    source = Path(__file__).resolve().parents[2] / "identity/transport/openapi.json"
    shipped = json.loads(source.read_text())["ops"]
    operations = source.parents[2] / "knowledge/domain/space_operations.json"
    if space_operations() != json.loads(operations.read_text()):
        raise ValueError("KnowledgeFS product operation mismatch")
    responses = source.parents[2] / "knowledge/usecase/space_models.json"
    if space_models() != json.loads(responses.read_text()):
        raise ValueError("KnowledgeFS product schema mismatch")
    from services.knowledge_fs import cleanup, cutover
    from pydantic.json_schema import models_json_schema

    inputs = [
        cutover.WorkspaceInventoryInput, cutover.ShadowAuthorizationObservationInput,
        cutover.ShadowCompletionInput, cutover.QuarantineResolutionInput,
        cutover.LegacyDependencyInput, cutover.FinalDeltaInput, cutover.CutoverSmokeResultsInput,
        cleanup.CleanupReadinessEvidenceInput, cleanup.CleanupApprovalInput,
        cleanup.CleanupStartInput, cleanup.CleanupCompletionEvidenceInput,
    ]
    _, schema = models_json_schema([(model, "validation") for model in inputs])
    contracts = source.parents[2] / "knowledge/domain/control/inputs.json"
    if schema["$defs"] != json.loads(contracts.read_text())["$defs"]:
        raise ValueError("KnowledgeFS operator input schema mismatch")
    # MCP advertises fixed tool contracts and bundles the release's CLI
    # guide. Keep both available in the Go-only image.
    from controllers.openapi import _mcp_tools as tools
    from controllers.openapi._mcp_protocol import _DUMP_OPTIONS

    mcp = {
        "instructions": tools.MCP_INSTRUCTIONS,
        "tools": [tool.model_dump(**_DUMP_OPTIONS) for tool in tools.tool_list()],
        "skill": tools.skill_bundle(),
        "upload": tools.UPLOAD_ID_SCHEMA,
        "folder": tools.FOLDER_UPLOAD_ID_SCHEMA,
        "properties": tools._KIND_INPUTS,
    }
    if json.loads(source.with_name("open_mcp.json").read_text()) != mcp:
        raise RuntimeError("OpenAPI MCP tool definitions or CLI guide have drifted")

    from services.knowledge_agent import mcp_server

    knowledge = {
        "serverInfo": mcp_server._SERVER_INFO,
        "instructions": mcp_server.INSTRUCTIONS,
        "models": {tool.name: tool.args.__name__ for tool in mcp_server.TOOLS},
        "tools": [mcp_server._definition(tool) for tool in mcp_server.TOOLS],
    }
    guide = source.parents[2] / "knowledge/domain/mcp_tools.json"
    if json.loads(guide.read_text()) != knowledge:
        raise RuntimeError("Knowledge MCP definitions have drifted")

    from typing import get_args
    from services.knowledge_fs.retrieval_contracts import KnowledgeFSPublicErrorCode, KnowledgeFSPublicFailureResponse

    failures = {
        "codes": sorted(get_args(KnowledgeFSPublicErrorCode)),
        "parameters": sorted(KnowledgeFSPublicFailureResponse._SAFE_PARAMETER_KEYS),
        "by_category": KnowledgeFSPublicFailureResponse._SAFE_MESSAGE_BY_CATEGORY,
        "by_code": KnowledgeFSPublicFailureResponse._SAFE_MESSAGE_BY_CODE,
        "by_status": {str(k): v for k, v in mcp_server._REJECTED_BY_STATUS.items()},
        "unreadable": mcp_server._UNREADABLE,
    }
    if json.loads(guide.with_name("mcp_failures.json").read_text()) != failures:
        raise RuntimeError("Knowledge MCP public messages have drifted")

    reference = build_catalog(app)["ops"]
    # Excluded app types must also disappear from the CLI's filter schema.
    reference["get.console_app"]["input"]["properties"]["mode"]["anyOf"][0]["enum"].remove("completion")
    # Settings share a route with a removed feature. Keep the enabled flag and
    # the 1.21.1 model selector, without advertising credential distribution.
    for op in ("describe.model.settings", "set.model.settings"):
        item = reference[op]
        item["summary"] = item["summary"].removesuffix(" and load-balancing entries")
        item["input"]["properties"]["config_from"]["description"] = "Source of the model configuration"
    settings = reference["set.model.settings"]
    del settings["bind"]["load_balancing"]
    del settings["input"]["properties"]["load_balancing"]
    settings["input"]["required"].remove("load_balancing")
    for example in settings["examples"]:
        del example["input"]["load_balancing"]
        example["title"] = "Enable a model"
    errors = [op for op, entry in shipped.items() if reference.get(op) != entry]
    if errors:
        raise RuntimeError(f"OpenAPI catalog drift: {errors}")
    routes = []
    for rule in app.url_map.iter_rules():
        if rule.endpoint == "static":
            continue
        view = app.view_functions[rule.endpoint]
        handler = getattr(view, "view_class", view)
        for method in rule.methods - {"OPTIONS", "HEAD"}:
            routes.append((method, rule.rule, f"{handler.__module__}.{handler.__name__}", rule.endpoint))

    # Enumerate opt-in work too. Never start a broker, worker or beat process.
    switches = set(re.findall(r"dify_config\.(ENABLE_[A-Z_]+)", (api / "extensions/ext_celery.py").read_text()))
    switches.update(
        {
            "WORKFLOW_LOG_CLEANUP_ENABLED",
            "OPS_AGENT_TRACE_ENABLED",
            "AGENT_SANDBOX_METERING_ENABLED",
            "MARKETPLACE_ENABLED",
            "EXTERNAL_AGENTS_ENABLED",
            "KNOWLEDGE_FS_BACKGROUND_WORKER_ENABLED",
            "KNOWLEDGE_FS_LIFECYCLE_WORKER_ENABLED",
            "KNOWLEDGE_FS_CAPABILITY_V2_ENABLED",
            "KNOWLEDGE_FS_INTEGRATED_PROVISION_READY",
            "KNOWLEDGE_FS_LEGACY_ACL_FREEZE_READY",
        }
    )
    for name in switches:
        if isinstance(getattr(dify_config, name, None), bool):
            setattr(dify_config, name, True)
    dify_config.AGENT_BACKEND_BASE_URL = "http://127.0.0.1:1"
    dify_config.AGENT_BACKEND_USE_FAKE = False
    dify_config.DISABLE_TELEMETRY = dify_config.CI = dify_config.DO_NOT_TRACK = False
    celery = ext_celery.init_app(app)
    # Lazy task imports from 'app' must use this offline registration context.
    module = types.ModuleType("app")
    module.app, module.celery = app, celery
    sys.modules["app"] = module
    with app.test_request_context("/"):
        declarations = builtin_tools()
    provider = source.parents[2] / "provider"
    if declarations != json.loads((provider / "domain/builtin.json").read_text()):
        raise ValueError("Bundled provider declarations differ from 1.21.1")
    for name in declarations:
        icon = api / "core/tools/builtin_tool/providers" / name / "_assets/icon.svg"
        if (provider / "transport/icons" / f"{name}.svg").read_bytes() != icon.read_bytes():
            raise ValueError(f"Bundled provider icon changed: {name}")
    declared = declared_tasks(api)
    with app.app_context():
        celery.loader.import_default_modules()
        for name in sorted({m for m, _ in declared}):
            importlib.import_module(name)
        tasks = [
            (name, t.run.__module__, t.run.__name__, getattr(t, "queue", None) or "-")
            for name, t in celery.tasks.items()
            if not name.startswith("celery.")
        ]
        registered = {(m, fn) for _, m, fn, _ in tasks}
        if registered != declared:
            raise ValueError(f"Task registration mismatch: {sorted(registered ^ declared)}")
        schedules = [
            (
                key,
                entry["task"],
                str(entry["schedule"]),
                json.dumps({k: v for k, v in entry.items() if k not in {"task", "schedule"}}, sort_keys=True),
            )
            for key, entry in celery.conf.beat_schedule.items()
        ]
    ext_commands.init_app(app)
    commands = [row for name, command in app.cli.commands.items() for row in command_rows(name, command)]
    return {"routes": routes, "tasks": tasks, "schedules": schedules, "commands": commands}


def offline(event, args):
    if event == "socket.connect":
        raise RuntimeError("Network access during inventory")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("api", type=Path)
    parser.add_argument("--documentation", type=Path, help="Export documents for allowed operations read from stdin")
    parser.add_argument("--write", action="store_true")
    parser.add_argument("--edition", default="COMMUNITY", choices=("COMMUNITY", "CLOUD", "ENTERPRISE"))
    args = parser.parse_args()
    if args.write and args.edition != "COMMUNITY":
        parser.error("Use the full community catalog as the reference")
    api = args.api.resolve()
    output = Path(__file__).resolve().parents[1] / "testdata/surface"
    if tomllib.loads((api / "pyproject.toml").read_text())["project"]["version"] != "1.21.1":
        parser.error("Expected a Dify 1.21.1 checkout")
    destination = args.documentation.resolve() if args.documentation else None
    sys.path.insert(0, str(api))
    sys.addaudithook(offline)
    with tempfile.TemporaryDirectory() as temp, contextlib.chdir(temp):
        os.environ.clear()
        os.environ.update(
            HOME=temp,
            FLASK_SKIP_DOTENV="1",
            DISABLE_TELEMETRY="true",
            DEPLOYMENT_EDITION=args.edition,
            DB_HOST="127.0.0.1",
            DB_PORT="1",
            REDIS_HOST="127.0.0.1",
            REDIS_PORT="1",
            CELERY_BROKER_URL="redis://127.0.0.1:1/10",
            CELERY_BROKER_VISIBILITY_TIMEOUT="172800",
            OPENAPI_ENABLED="true",
            OPENAPI_MCP_ENABLED="true",
            SWAGGER_UI_ENABLED="true",
            HUMAN_INPUT_IM_EVENT_TRANSPORT_MODE="WEBHOOK",
            RBAC_ENABLED="true",
            SECRET_KEY="offline-only",
        )
        items = catalog(api, destination)
    for name, rows in items.items():
        path = output / f"{name}.tsv"
        actual = ["\t".join(row) for row in sorted(rows)]
        if args.write:
            output.mkdir(exist_ok=True, parents=True)
            path.write_text("\n".join(actual) + "\n")
        expected = path.read_text().splitlines()
        if name == "tasks" and args.edition == "CLOUD":
            # The three async workflow tasks use plan-specific queues in Cloud.
            queues = {
                f"tasks.async_workflow_tasks.execute_workflow_{plan}": f"workflow_{plan}"
                for plan in ("professional", "team", "sandbox")
            }
            for i, row in enumerate(expected):
                if queue := queues.get(row.partition("\t")[0]):
                    expected[i] = row.rsplit("\t", 1)[0] + "\t" + queue
        if name == "schedules" and args.edition != "COMMUNITY":
            expected = [row for row in expected if not row.startswith("community_telemetry_heartbeat\t")]
        if actual != expected:
            raise ValueError(f"{name} mismatch: {sorted(set(actual) ^ set(expected))[:5]}")
        print(f"{args.edition}: {len(rows)} {name}")


if __name__ == "__main__":
    main()
