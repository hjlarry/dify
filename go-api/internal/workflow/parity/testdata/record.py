"""Reproduce versioned Graphon evidence using only local synthetic dependencies."""

import argparse
import hashlib
import json
import logging
import re
import socket
import subprocess
import sys
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from dataclasses import replace
from datetime import datetime, timedelta
from functools import partial
from importlib.metadata import version
from pathlib import Path
from threading import Barrier
from types import SimpleNamespace
from unittest.mock import patch

import yaml
from cases import definitions
from sqlalchemy import create_engine

GO = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(GO.parent / "api"))

from configs import dify_config
from core.app.entities.app_invoke_entities import WorkflowAppGenerateEntity
from core.app.layers.pause_state_persist_layer import (
    WorkflowResumptionContext,
    _WorkflowGenerateEntityWrapper,
)
from core.db.session_factory import configure_session_factory
from core.workflow.node_factory import (
    DefaultWorkflowCodeExecutor,
    DifyNodeFactory,
    get_node_type_classes_mapping,
)
from core.workflow.nodes.human_input.callback import DifyHITLCallback
from core.workflow.nodes.human_input.enums import HumanInputFormStatus
from core.workflow.workflow_entry import iter_dify_graph_engine_events
from core.workflow.workflow_tool_container_handler import (
    WorkflowToolContainerHandler,
    WorkflowToolNestedContainerHandler,
)
from graphon.engine import Engine
from graphon.engine.command import AbortCommand, InMemoryChannel
from graphon.engine.container_handler.builtin.loop import LoopContainerHandler
from graphon.engine.filter import ResponseStreamFilter
from graphon.engine.layer import ExecutionLimitsLayer
from graphon.enums import WorkflowNodeExecutionStatus
from graphon.file import File
from graphon.graph import Graph
from graphon.node_events import NodeRunResult
from graphon.nodes.base.node import Node
from graphon.nodes.code.exc import CodeNodeError
from graphon.runtime import RuntimeState
from tests.helpers.workflow.mock_config import MockConfig
from tests.helpers.workflow.mock_factory import _DEFAULT_MOCK_NODE_TYPES
from tests.helpers.workflow.mock_nodes import MockNodeMixin, _TestJinja2Renderer
from tests.helpers.workflow.table_runner import WorkflowRunner

UUID = re.compile(r"\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b")
TERMINALS = {"GraphRunSucceeded", "GraphRunPartialSucceeded", "GraphRunFailed", "GraphRunAborted", "GraphRunPaused"}


def encoded(obj):
    return json.dumps(obj, ensure_ascii=False, sort_keys=True, separators=(",", ":"), allow_nan=False)


def digest(value):
    return hashlib.sha256(value.encode()).hexdigest()


def normalize(value):
    # Keep references linked, even inside the nested JSON strings of a pause.
    ids = {}

    def sub(m):
        return ids.setdefault(m[0], f"00000000-0000-4000-8000-{len(ids) + 1:012d}")

    return json.loads(UUID.sub(sub, encoded(value)))


def event_data(event):
    name = type(event).__name__.removesuffix("Event")
    fields = event.model_dump(mode="json", warnings="error")
    row = {"kind": name}
    for key in (
        "node_id",
        "node_type",
        "node_version",
        "frame_id",
        "parent_frame_id",
        "root_node_id",
        "index",
        "source_node_id",
        "target_node_id",
        "edge_id",
        "source_handle",
        "selector",
        "chunk",
        "is_final",
        "reason",
        "reasons",
        "outcome",
        "error",
        "exceptions_count",
        "action_id",
        "outputs",
        "inputs",
    ):
        if fields.get(key) is not None:
            row[key] = fields[key]
    if fields.get("retry_index"):
        row["retry_index"] = fields["retry_index"]
    if name == "FrameVariablesUpdated":
        if fields.get("completed_node"):
            row["node_id"] = fields["completed_node"]["node_id"]
        row["writes"] = [
            {"selector": v["selector"], "value": v["value"], "type": v["value_type"]} for v in fields["variables"]
        ]
    result = fields.get("node_run_result")
    if result and result["status"] != "pending":
        for k in ("status", "inputs", "outputs", "error_type", "edge_source_handle"):
            if result.get(k) is not None:
                row[k] = result[k]
        if result["llm_usage"]["total_tokens"]:
            row["usage"] = {k: v for k, v in result["llm_usage"].items() if k.endswith("_tokens")}
    return row


class Forms:
    def __init__(self, control):
        self.phase = 0
        self.control = control
        self.by_id = {}

    def get_form(self, node_id, *, form_id):
        submitted = self.phase >= (2 if node_id == "audit" else 1)
        expired = submitted and self.control == "timeout"
        now = datetime.now()
        status = HumanInputFormStatus.WAITING
        if submitted:
            status = HumanInputFormStatus.TIMEOUT if expired else HumanInputFormStatus.SUBMITTED
        form = SimpleNamespace(
            id=form_id,
            app_id="test_app",
            node_id=node_id,
            status=status,
            created_at=now,
            expiration_time=now + timedelta(days=1),
            submitted=submitted and not expired,
            submitted_data={},
            selected_action_id="approve",
            rendered_content="Proceed?",
        )
        self.by_id[form_id] = form
        return form

    def get_by_form_id(self, form_id):
        return self.by_id[form_id]


def record_pause(state, stream, case, phase):
    # Serialize the same discriminated envelope as WorkflowRunAgg.
    entity = WorkflowAppGenerateEntity(
        task_id="task",
        user_id="test_user",
        user_from="account",
        workflow_execution_id="run",
        inputs=case["inputs"],
        files=[],
        invoke_from="debugger",
        stream=True,
        root_node_id="start",
        app_config={
            "tenant_id": "test_tenant",
            "app_id": "test_app",
            "app_mode": "workflow",
            "workflow_id": "test_workflow",
        },
    )
    snapshot = json.loads(state.dumps())
    snapshot["start_at"] = 123.0
    envelope = WorkflowResumptionContext(
        generate_entity=_WorkflowGenerateEntityWrapper(entity=entity),
        elapsed_time=1.25,
        serialized_graph_runtime_state=encoded(snapshot),
        serialized_response_stream_filter_state=stream.dumps(),
    )
    raw = envelope.dumps()
    if case["name"] == "legacy_resume":
        obj = json.loads(raw)
        del obj["serialized_response_stream_filter_state"]
        raw = encoded(obj)
    return {
        "row": {
            "id": f"pause-{phase}",
            "workflow_id": "test_workflow",
            "workflow_run_id": "run",
            "state_object_key": f"offline/{case['name']}/{phase}.json",
            "resumed_at": None,
        },
        "object": raw,
    }


def run_concurrent(runner, cases):
    # Start independent runtimes with the same workflow, sharing no writable pools.
    barrier = Barrier(len(cases), timeout=5)

    def execute(case):
        graph, state = runner.create_graph_from_fixture({"workflow": case["workflow"]}, query=case["inputs"]["query"])
        raw = []
        engine = Engine(graph=graph, runtime_state=state, workers=1)
        original = engine.run

        def observe():
            for ev in original():
                raw.append(event_data(ev))
                if raw[-1]["kind"] == "GraphRunStarted":
                    barrier.wait()
                yield ev

        with patch.object(engine, "run", observe):
            visible = [
                event_data(e)
                for e in iter_dify_graph_engine_events(engine)
                if type(e).__name__ == "NodeRunStreamChunkEvent"
            ]
        if raw[-1].get("outputs") != {"query": case["inputs"]["query"]}:
            raise ValueError("concurrent inputs leaked")
        return normalize(
            {
                "calls": [],
                "hidden": [],
                "phases": [
                    {"raw": raw, "visible": visible, "steps": state.node_run_steps, "tokens": state.total_tokens}
                ],
            }
        )

    with ThreadPoolExecutor(max_workers=len(cases)) as pool:
        return {c["name"]: result for c, result in zip(cases, pool.map(execute, cases), strict=True)}


def run_case(runner, case, prefix=()):
    control = case.get("control")
    forms = Forms(control)
    mock = MockConfig()
    for name, outputs in case.get("responses", {}).items():
        mock.set_node_outputs(name, outputs)
    calls = []
    channel = InMemoryChannel()

    def code_executor(*, language, code, inputs):
        call = {"code": code, "inputs": inputs}
        calls.append(call)
        if control == "stop_active":
            channel.send_command(AbortCommand(reason="stop during call"))
        if code == "code_node":
            value = [1, 2, 3]
        elif code == "code_inner_node":
            item = inputs["arg1"]
            if item == 2 and control not in ("flat", "nested"):
                raise CodeNodeError("bad item")
            value = [item, item * 10]
        elif len(calls) <= case.get("failures", 0):
            raise CodeNodeError("service unavailable")
        else:
            value = f"{code}({inputs.get('arg')})"
        call["outputs"] = {"result": value}
        return call["outputs"]

    def callback(factory, *, node_data, execution_id_getter):
        return DifyHITLCallback(form_repository=forms, node_data=node_data, execution_id_getter=execution_id_getter)

    with ExitStack() as stack:
        # Keep all control, code, assignment and container implementations real.
        externals = {
            k: v
            for k, v in _DEFAULT_MOCK_NODE_TYPES.items()
            if k
            in (
                "tool",
                "llm",
                "http-request",
                "knowledge-retrieval",
                "agent",
                "parameter-extractor",
                "question-classifier",
                "document-extractor",
            )
        }
        handlers = ()
        hidden = []
        if "child" in case:
            from tests.unit_tests.core.workflow.test_workflow_tool_container_handler import (
                _workflow_tool_container_workflow_tool_node,
                _workflow_tool_container_workflow_tool_source,
            )

            del externals["tool"]
            _, runtime, _ = _workflow_tool_container_workflow_tool_node()
            source = replace(_workflow_tool_container_workflow_tool_source(), graph_config=case["child"]["graph"])
            stack.enter_context(patch("core.workflow.node_factory.DifyToolNodeRuntime", return_value=runtime))
            if control == "depth_limit":
                stack.enter_context(patch.object(dify_config, "WORKFLOW_CALL_MAX_DEPTH", 0))
            listeners = {}
            handlers = (
                partial(
                    WorkflowToolNestedContainerHandler, handler_factory=LoopContainerHandler, event_listeners=listeners
                ),
                partial(
                    WorkflowToolContainerHandler,
                    sources={source.workflow_id: source},
                    event_listeners=listeners,
                    event_listener_factory=lambda *_: lambda ev: hidden.append(event_data(ev)),
                ),
            )
        if case["name"] in ("native_agent", "external_knowledge"):
            cls = (
                get_node_type_classes_mapping()["agent"]["2"]
                if case["name"] == "native_agent"
                else get_node_type_classes_mapping()["knowledge-retrieval-v2"]["1"]
            )
            externals.pop("agent")
            stack.enter_context(
                patch("core.workflow.node_factory.build_knowledge_fs_node_dependencies", return_value={})
            )
            stack.enter_context(
                patch("clients.agent_backend.factory.create_agent_backend_run_client", return_value=object())
            )

            def invoke(instance):
                outputs = case["responses"][instance.id]
                inputs = {"query": case["inputs"]["query"]}
                calls.append({"node": instance.id, "inputs": inputs, "outputs": outputs})
                return NodeRunResult(status=WorkflowNodeExecutionStatus.SUCCEEDED, inputs=inputs, outputs=outputs)

            stack.enter_context(patch.object(cls, "_run", invoke))
        stack.enter_context(patch.dict(_DEFAULT_MOCK_NODE_TYPES, externals, clear=True))
        stack.enter_context(patch("core.workflow.node_factory.CodeExecutorJinja2TemplateRenderer", _TestJinja2Renderer))

        # Dify's mock subclasses replace _run but some inherit service-specific
        # constructors. Their offline implementations only use validated node
        # data, execution context and the recorded boundary responses.
        def offline_node(self, node_id, data, *, init_params, runtime_state, mock_config, **kwargs):
            Node.__init__(self, node_id=node_id, data=data, init_params=init_params, runtime_state=runtime_state)
            self.mock_config = mock_config

        stack.enter_context(patch.object(MockNodeMixin, "__init__", offline_node))
        get_outputs = MockNodeMixin._get_mock_outputs

        def external(node, defaults):
            outputs = get_outputs(node, defaults)
            calls.append({"node": node.id, "outputs": outputs})
            return outputs

        stack.enter_context(patch.object(MockNodeMixin, "_get_mock_outputs", external))
        stack.enter_context(patch.object(DefaultWorkflowCodeExecutor, "execute", staticmethod(code_executor)))
        stack.enter_context(patch.object(DifyNodeFactory, "_build_human_input_callback", callback))
        stack.enter_context(
            patch("core.workflow.workflow_entry.HumanInputFormSubmissionRepository", return_value=forms)
        )
        if control == "stop_retry":
            stack.enter_context(
                patch(
                    "graphon.engine.event.node_failure.time",
                    SimpleNamespace(
                        sleep=lambda seconds: channel.send_command(AbortCommand(reason="stop during retry"))
                    ),
                )
            )
        if control == "time_limit":
            clock = iter([10, 12, 12, 12, 12])
            stack.enter_context(
                patch(
                    "graphon.engine.layer.builtin.execution_limits.time", SimpleNamespace(time=lambda: next(clock, 12))
                )
            )
        try:
            graph, state = runner.create_graph_from_fixture(
                {"workflow": case["workflow"]},
                query=case["inputs"]["query"],
                inputs=case["inputs"],
                use_mock_factory=not case.get("child"),
                mock_config=mock,
            )
        except Exception as exc:
            if not case.get("invalid"):
                raise
            return {"rejection": {"stage": "graph_init", "type": type(exc).__name__, "message": str(exc)}}

        if control in ("flat", "nested"):
            # Force the opposite completion order without timing-dependent sleeps.
            pending = []
            put = state.ready_queue.put

            def reverse(task):
                if getattr(task, "node_id", None) == "code_inner_node":
                    pending.append(task)
                    if len(pending) == 3:
                        for item in reversed(pending):
                            put(item)
                    return
                put(task)

            stack.enter_context(patch.object(state.ready_queue, "put", reverse))
        if file := case.get("file"):
            state.variable_pool.add(("sys", "files"), [File(**file)])
        if case["family"] == "pause":
            state.variable_pool.add(("sys", "workflow_run_id"), "run")
        stream = ResponseStreamFilter()
        phases = list(prefix)
        while True:
            if phases:
                resume = WorkflowResumptionContext.loads(phases[-1]["pause"]["object"])
                forms.phase = len(phases)
                state = RuntimeState.from_snapshot(resume.serialized_graph_runtime_state)
                stream = resume.get_response_stream_filter()
                graph = Graph.init(
                    graph_config=case["workflow"]["graph"],
                    node_factory=graph.node_factory.with_runtime_state(state),
                    root_node_id="start",
                )
                channel = InMemoryChannel()
            entry = Engine(
                graph=graph,
                runtime_state=state,
                command_channel=channel,
                workers=1,
                container_handler_factories=handlers,
            )
            if control in ("step_limit", "time_limit"):
                entry.add_layer(ExecutionLimitsLayer(max_steps=1 if control == "step_limit" else 100, max_time=1))
            raw = []
            original = entry.run

            def observe(original=original, raw=raw):
                for event in original():
                    raw.append(event_data(event))
                    yield event

            with patch.object(entry, "run", observe):
                filtered = []
                try:
                    filtered.extend(event_data(e) for e in iter_dify_graph_engine_events(entry, stream))
                except RuntimeError as error:
                    # Engine.run re-raises the failure after emitting GraphRunFailedEvent.
                    if not raw or raw[-1]["kind"] != "GraphRunFailed" or raw[-1]["error"] != str(error):
                        raise
            if raw[-1]["kind"] not in TERMINALS:
                raise ValueError(f"unterminated case {case['name']}")
            phase = {
                "raw": raw,
                "visible": [
                    e
                    for e in filtered
                    if e["kind"]
                    in ("NodeRunStreamChunk", "NodeRunHumanInputFormFilled", "NodeRunHumanInputFormTimeout")
                ],
                "tokens": state.total_tokens,
                "steps": state.node_run_steps,
            }
            phases.append(phase)
            if raw[-1]["kind"] != "GraphRunPaused":
                break
            if len(phases) > 2:
                raise ValueError("stalled pause")
            phase["pause"] = record_pause(state, stream, case, len(phases))
        return normalize({"phases": phases, "calls": calls, "hidden": hidden})


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("out", type=Path)
    parser.add_argument("names", nargs="*")
    parser.add_argument("--check-resume", action="store_true", help="Replay the stored pause objects in a new process")
    args = parser.parse_args()
    plan = yaml.safe_load((GO / "spec/TASKS.yaml").read_text())
    subprocess.run(["git", "diff", "--quiet", plan["source_commit"], "--", "api"], cwd=GO.parent, check=True)
    if version("graphon") != plan["graphon_version"] or dify_config.project.version != plan["baseline"]:
        raise RuntimeError("Unexpected Dify or Graphon version")
    configure_session_factory(create_engine("sqlite://"))
    runner = WorkflowRunner()
    registry = {
        k: sorted(v for v in versions if v != "latest" and (k, v) != ("human-input", "2"))
        for k, versions in get_node_type_classes_mapping().items()
        if k not in ("datasource", "knowledge-index")
    }
    manifest = {
        "dify": plan["baseline"],
        "commit": plan["source_commit"],
        "graphon": version("graphon"),
        "registry": registry,
        "cases": [],
    }
    args.out.mkdir(parents=True, exist_ok=True)
    with patch.object(socket.socket, "connect", side_effect=RuntimeError("network disabled during recording")):
        cases = list(definitions(runner))
        if args.check_resume:
            for case in cases:
                if case["family"] != "pause":
                    continue
                expected = json.loads((args.out / (case["name"] + ".json")).read_text())["expected"]["phases"]
                for i in range(1, len(expected)):
                    actual = run_case(runner, case, prefix=expected[:i])
                    if actual["calls"] or actual["phases"] != expected:
                        raise ValueError(f"unexpected recovery for {case['name']} pause {i}")
                    print(case["name"], "recovered", i)
            return
        concurrent = run_concurrent(runner, [c for c in cases if c.get("concurrent")])
        for case in cases:
            name = case["name"]
            if args.names and name not in args.names:
                continue
            result = concurrent[name] if name in concurrent else run_case(runner, case)
            print(
                name,
                [p["raw"][-1]["kind"] for p in result.get("phases", [])],
                result.get("rejection", {}).get("type", ""),
                flush=True,
            )
            data = encoded({"case": case, "expected": result}) + "\n"
            manifest["cases"].append(
                {
                    "name": name,
                    "family": case["family"],
                    "sha256": digest(data),
                    "graph": digest(encoded(case["workflow"])),
                    "inputs": digest(encoded(case["inputs"])),
                }
            )
            (args.out / f"{name}.json").write_text(data)
    (args.out / "manifest.json").write_text(json.dumps(manifest, sort_keys=True, indent=2) + "\n")


if __name__ == "__main__":
    logging.disable(logging.CRITICAL)
    main()
