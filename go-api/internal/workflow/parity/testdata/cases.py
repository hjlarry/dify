"""Synthetic, unprivileged inputs to the pinned Dify workflow test runner."""

import itertools
from copy import deepcopy


def node(name, kind, **data):
    return {"id": name, "data": {"type": kind, "title": name, **data}}


def graph(nodes, links):
    edges = []
    for i, (src, dst, *handle) in enumerate(links):
        edges.append({"id": f"e{i}", "source": src, "target": dst, "sourceHandle": handle[0] if handle else "source"})
    return {"graph": {"nodes": nodes, "edges": edges}}


def chain(*nodes):
    return graph(list(nodes), [(a["id"], b["id"]) for a, b in itertools.pairwise(nodes)])


def end(**outputs):
    return node("end", "end", outputs=[{"variable": k, "value_selector": v.split(".")} for k, v in outputs.items()])


def answer(template, name="answer"):
    return node(name, "answer", variables=[], answer=template)


def code(name, source="sys.query", **opts):
    return node(
        name,
        "code",
        code=name,
        code_language="python3",
        variables=[{"variable": "arg", "value_selector": source.split(".")}],
        outputs={"result": {"type": "string"}},
        **opts,
    )


def human(name):
    return node(
        name,
        "human-input",
        version="1",
        form_content="Proceed?",
        inputs=[],
        user_actions=[{"id": "approve", "title": "Approve"}],
    )


def definitions(runner):
    def load(name):
        workflow = deepcopy(runner.load_fixture(name)["workflow"])
        selected = {"graph": {key: workflow["graph"][key] for key in ("nodes", "edges")}}
        if workflow.get("conversation_variables"):
            selected["conversation_variables"] = workflow["conversation_variables"]
        return selected

    start = node("start", "start", variables=[])

    def example(family, name, workflow, **options):
        return {
            "family": family,
            "name": name,
            "workflow": deepcopy(workflow),
            "inputs": {"query": "hello Go"},
            **options,
        }

    plain = load("simple_passthrough_workflow")
    yield example("graphs", "published", plain, version="2026-01-01 00:00:00")
    yield example("graphs", "draft", plain, version="draft", inputs={"query": "unpublished"})
    yield example("graphs", "end_legacy", load("end_node_without_value_type_field_workflow"))
    for kind in ("missing_type", "unknown_type", "duplicate_edge", "cross_scope", "no_root", "dangling_edge"):
        workflow = chain(start, code("mid"), end(value="mid.result"))
        g = workflow["graph"]
        if kind == "missing_type":
            del g["nodes"][1]["data"]["type"]
        if kind == "unknown_type":
            g["nodes"][1]["data"]["type"] = "unknown-node"
        if kind == "duplicate_edge":
            g["edges"][1]["id"] = g["edges"][0]["id"]
        if kind == "cross_scope":
            workflow = load("iteration_flatten_output_enabled_workflow")
            workflow["graph"]["edges"].append(
                {"id": "bad", "source": "start_node", "target": "code_inner_node", "sourceHandle": "source"}
            )
        if kind == "no_root":
            g["nodes"] = g["nodes"][1:]
            g["edges"] = g["edges"][1:]
        if kind == "dangling_edge":
            g["edges"][0]["target"] = "absent"
        yield example("graphs", kind, workflow, invalid=True)

    cond = load("conditional_hello_branching_workflow")["graph"]["nodes"][2]["data"]
    cond["cases"][0]["conditions"][0]["variable_selector"] = ["start", "query"]
    branch = {"id": "branch", "data": cond}
    nodes = [start, branch, code("a"), code("b"), code("skipped", "b.result"), answer("{{#start.query#}}")]
    edges = [
        ("start", "branch"),
        ("branch", "a", "true"),
        ("branch", "b", "false"),
        ("b", "skipped"),
        ("a", "answer"),
        ("skipped", "answer"),
    ]
    for label, q in (("live_join", "hello"), ("other_join", "bye")):
        yield example("variables", label, graph(nodes, edges), inputs={"query": q})
    yield example("variables", "all_skipped", graph(nodes, edges[0:1] + edges[2:4] + edges[5:]))
    yield example(
        "variables",
        "diamond",
        graph(
            [start, code("left"), code("right"), end(a="left.result", b="right.result")],
            [("start", "left"), ("start", "right"), ("left", "end"), ("right", "end")],
        ),
    )
    yield example(
        "variables",
        "nested_null",
        chain(
            start,
            end(name="start.payload.user.name", empty="start.payload.user.empty", missing="start.payload.user.absent"),
        ),
        inputs={"query": "nested", "payload": {"user": {"name": "Alice", "empty": None}}},
    )
    yield example("variables", "files", chain(start, end(files="sys.files")))
    for name, fixture in (
        ("conversation_v1", "test_streaming_conversation_variables_v1_overwrite"),
        ("conversation_v2", "test_streaming_conversation_variables"),
    ):
        yield example("variables", name, load(fixture))

    retry = {"retry_enabled": True, "max_retries": 1, "retry_interval": 1}
    for name in ("retry_then_ok", "retry_exhausted", "default_value", "fail_branch", "stop_retry"):
        extra = {"retry_config": retry}
        if name == "default_value":
            extra.update(
                error_strategy="default-value", default_value=[{"key": "result", "type": "string", "value": "fallback"}]
            )
        if name == "fail_branch":
            extra["error_strategy"] = "fail-branch"
        workflow = chain(start, code("service", **extra), end(value="service.result"))
        if name == "fail_branch":
            workflow["graph"]["edges"][1]["sourceHandle"] = "fail-branch"
            workflow["graph"]["nodes"][2] = end(error="service.error_message")
        yield example("control", name, workflow, control=name, failures=1 if name == "retry_then_ok" else 2)
    for name in ("step_limit", "time_limit", "stop_active"):
        yield example(
            "control", name, chain(start, code("service"), code("after"), end(value="after.result")), control=name
        )

    responses = {"llm": {"text": "Quiet Night Thought"}, "dufu": {"text": "Spring View"}}
    issue = load("response_stream_filter_issue_170_workflow")
    yield example("stream", "issue_170", issue, responses=responses)
    llm = issue["graph"]["nodes"][1]
    dufu = issue["graph"]["nodes"][2]
    yield example(
        "stream",
        "parallel_reverse",
        graph(
            [start, llm, dufu, answer("{{#llm.text#}} / {{#dufu.text#}}")],
            [("start", "dufu"), ("start", "llm"), ("llm", "answer"), ("dufu", "answer")],
        ),
        responses=responses,
    )
    yield example(
        "stream", "repeated_selector", chain(start, llm, answer("{{#llm.text#}} + {{#llm.text#}}")), responses=responses
    )
    yield example(
        "stream",
        "skipped_answer",
        graph(
            [start, branch, answer("only"), answer("hidden", "skip")],
            [("start", "branch"), ("branch", "answer", "true"), ("branch", "skip", "false")],
        ),
    )
    yield example("stream", "loop_answer", load("loop_contains_answer"))

    yield example("containers", "loop_break", load("increment_loop_with_break_condition_workflow"))
    for mode in ("flat", "nested", "continue-on-error", "remove-abnormal-output", "terminated"):
        workflow = load("iteration_flatten_output_" + ("enabled" if mode == "flat" else "disabled") + "_workflow")
        for n in workflow["graph"]["nodes"]:
            if n["data"]["type"] == "code":
                n["data"]["code"] = n["id"]
            if n["id"] == "iteration_node":
                n["data"].update(is_parallel=True, parallel_nums=3)
                if mode not in ("flat", "nested"):
                    n["data"]["error_handle_mode"] = mode
        yield example("containers", "iteration_" + mode.replace("-", "_"), workflow, control=mode)

    tool = load("chatflow_time_tool_static_output_workflow")["graph"]["nodes"][2]
    tool["id"] = "tool"
    requests = {"tool": {"text": "tool result", "files": [], "json": []}}
    for kind in ("resume", "legacy_resume", "timeout", "parallel_forms"):
        cards = [human("review")]
        if kind == "parallel_forms":
            cards.append(human("audit"))
        previous = answer("opened {{#tool.text#}}. ", "before")
        out = answer("done {{#review.__action_id#}}")
        links = [("start", "tool"), ("tool", "before")] + [("before", n["id"]) for n in cards]
        links.extend((n["id"], "answer", "__timeout" if kind == "timeout" else "approve") for n in cards)
        yield example(
            "pause", kind, graph([start, tool, previous, *cards, out], links), control=kind, responses=requests
        )

    yield example(
        "nodes",
        "http_tool",
        load("http_request_with_json_tool_workflow"),
        responses={
            "http_node": {"status_code": 200, "body": "ok", "headers": {}, "files": []},
            "tool_node": {"text": "result", "files": [], "json": []},
        },
    )
    yield example(
        "nodes",
        "structured_llm",
        load("basic_llm_chat_workflow"),
        responses={"llm_node": {"text": "structured output", "structured_output": {"class": "support"}}},
    )

    variables = {"variable": "text", "value_selector": ["sys", "query"]}
    template = node("render", "template-transform", template="Hello {{ text }}!", variables=[variables])
    agg = node(
        "select", "variable-aggregator", output_type="string", variables=[["absent", "value"], ["render", "output"]]
    )
    yield example("nodes", "template_aggregate", chain(start, template, agg, end(text="select.output")))
    alias = deepcopy(agg)
    alias["data"]["type"] = "variable-assigner"
    yield example("nodes", "legacy_aggregate", chain(start, template, alias, end(text="select.output")))
    sort = node(
        "sort",
        "list-operator",
        variable=["start", "values"],
        filter_by={},
        order_by={"enabled": True, "value": "asc"},
        limit={"enabled": True, "size": 2},
    )
    yield example(
        "nodes",
        "list_order",
        chain(start, sort, end(items="sort.result", size="sort.length")),
        inputs={"values": [4, 9, 1], "query": "list"},
    )
    model = llm["data"]["model"]
    route = node(
        "route",
        "question-classifier",
        model=model,
        query_variable_selector=["sys", "query"],
        classes=[{"id": "support", "name": "support"}, {"id": "sales", "name": "sales"}],
    )
    extract = node(
        "extract",
        "parameter-extractor",
        model=model,
        query=["sys", "query"],
        reasoning_mode="prompt",
        parameters=[{"name": "topic", "type": "string", "required": True, "description": "subject"}],
    )
    yield example(
        "nodes",
        "classify_extract",
        graph(
            [start, route, extract, end(topic="extract.topic")],
            [("start", "route"), ("route", "extract", "support"), ("extract", "end")],
        ),
        responses={
            "route": {"class_name": "support"},
            "extract": {"topic": "billing", "__is_success": 1, "__reason": ""},
        },
    )
    lookup = node(
        "lookup",
        "knowledge-retrieval",
        query_variable_selector=["sys", "query"],
        dataset_ids=["kb"],
        retrieval_mode="multiple",
        multiple_retrieval_config={"top_k": 2, "reranking_enable": False},
    )
    yield example(
        "nodes",
        "retrieval",
        chain(start, lookup, end(result="lookup.result")),
        responses={"lookup": {"result": [{"title": "test", "content": "reference", "metadata": {"dataset_id": "kb"}}]}},
    )
    for v in ("1", "2"):
        agent = node("agent", "agent", version=v, agent_strategy_provider_name="plugin", agent_strategy_name="offline")
        yield example(
            "nodes",
            "agent_legacy_v" + v,
            chain(start, agent, end(text="agent.text")),
            responses={"agent": {"text": "agent reply", "files": [], "json": []}},
        )
    extract_doc = node("document", "document-extractor", variable_selector=["sys", "files"])
    yield example(
        "nodes",
        "document",
        chain(start, extract_doc, end(text="document.text")),
        responses={"document": {"text": ["document contents"]}},
        file={
            "type": "document",
            "transfer_method": "remote_url",
            "remote_url": "https://example.test/document.txt",
            "filename": "document.txt",
            "mime_type": "text/plain",
            "extension": ".txt",
            "size": 17,
        },
    )
    for kind, values in (
        ("trigger-webhook", {}),
        (
            "trigger-plugin",
            {
                "plugin_id": "plugin",
                "provider_id": "provider",
                "subscription_id": "sub",
                "event_name": "created",
                "plugin_unique_identifier": "example/plugin:1",
            },
        ),
        ("trigger-schedule", {"mode": "cron", "cron_expression": "0 * * * *"}),
    ):
        yield example("nodes", kind.replace("-", "_"), chain(node("trigger", kind, **values), end()))
    # The child reuses both an outer root and an outer loop-end identifier.
    loop_data = {"loop_count": 3, "break_conditions": [], "logical_operator": "and"}
    inner = graph(
        [
            start,
            node("inner", "loop", start_node_id="inner-start", **loop_data),
            node("inner-start", "loop-start", loop_id="inner"),
            node("exit", "loop-end", loop_id="inner"),
            end(rounds="inner.loop_round"),
        ],
        [("start", "inner"), ("inner-start", "exit"), ("inner", "end")],
    )
    outer_loop = node(
        "outer",
        "loop",
        start_node_id="outer-start",
        loop_variables=[{"id": "guard", "label": "guard", "var_type": "number", "value_type": "constant", "value": 0}],
        **loop_data,
    )
    check = node(
        "check",
        "if-else",
        loop_id="outer",
        cases=[
            {
                "case_id": "true",
                "logical_operator": "and",
                "conditions": [{"comparison_operator": "=", "variable_selector": ["outer", "guard"], "value": "1"}],
            }
        ],
    )
    workflow_tool = node(
        "tool",
        "tool",
        provider_type="workflow",
        provider_id="workflow-provider",
        provider_name="workflow-provider",
        tool_name="nested-workflow",
        tool_label="Nested Workflow",
        tool_configurations={},
        tool_parameters={},
    )
    outer = graph(
        [
            start,
            outer_loop,
            node("outer-start", "loop-start", loop_id="outer"),
            check,
            {"id": "tool", "data": {**workflow_tool["data"], "loop_id": "outer"}},
            node("exit", "loop-end", loop_id="outer"),
            end(rounds="outer.loop_round"),
        ],
        [
            ("start", "outer"),
            ("outer", "end"),
            ("outer-start", "check"),
            ("check", "exit", "true"),
            ("check", "tool", "false"),
        ],
    )
    yield example("containers", "nested_workflow", outer, child=inner)
    yield example(
        "containers",
        "depth_limit",
        chain(start, workflow_tool, end(value="tool.text")),
        child=inner,
        control="depth_limit",
    )

    native = node("native", "agent", version="2", agent_node_kind="dify_agent", agent_task="Summarize the incident")
    yield example(
        "nodes",
        "native_agent",
        chain(start, native, end(text="native.text")),
        responses={"native": {"text": "incident summary"}},
    )
    yield example(
        "nodes",
        "external_knowledge",
        load("knowledge_retrieval_v2_workflow"),
        responses={"retrieval-v2": {"result": [{"content": "handbook", "title": "Setup"}]}},
    )
    for q in ("alpha", "beta"):
        yield example(
            "variables", "isolated_" + q, chain(start, end(query="start.query")), inputs={"query": q}, concurrent=True
        )
