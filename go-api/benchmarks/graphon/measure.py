"""Local paired Graphon benchmarks. Each measured cell has its own process."""

import argparse
import hashlib
import json
import math
import os
import platform
import resource
import subprocess
import sys
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from importlib.metadata import version
from pathlib import Path

HERE = Path(__file__).resolve().parent


def workload(name):
    nodes, edges = [], []
    values = {"query": "hello 世界"}
    answer = visible = values["query"]

    def node(key, kind, parent=None, **config):
        row = {"id": key, "data": {"title": key, "type": kind, **config}}
        if parent:
            row["parentId"] = parent
            row["data"].update(iteration_id=parent, isInIteration=True)
        nodes.append(row)

    def edge(src, dst):
        edges.append({"id": str(len(edges)), "source": src, "target": dst, "sourceHandle": "source"})

    def end(source, field, value_type="string"):
        node(
            "end",
            "end",
            outputs=[{"variable": "answer", "value_selector": [source, field], "value_type": value_type}],
        )
        edge(source, "end")

    node("start", "start", variables=[])
    if name in ("cold", "hot", "fanout"):
        width = 16 if name == "fanout" else 1
        for index in range(width):
            key = f"pick{index}"
            node(key, "variable-aggregator", output_type="string", variables=[["start", "query"]])
            edge("start", key)
        end("pick0", "output")
        for index in range(1, width):
            edge(f"pick{index}", "end")
    elif name == "nested":
        values.update(outer=["a", "b", "c", "d"], inner=["x", "y", "z"])
        for key, parent, output in (("rows", None, "columns"), ("columns", "rows", "pick")):
            node(
                key,
                "iteration",
                parent,
                start_node_id=key + "_start",
                is_parallel=False,
                iterator_selector=["start", "inner" if parent else "outer"],
                iterator_input_type="array[string]",
                output_selector=[output, "output"],
                output_type="array[string]" if parent else "array[array[string]]",
                error_handle_mode="terminated",
                flatten_output=False,
            )
            node(key + "_start", "iteration-start", key)
        node("pick", "variable-aggregator", "columns", output_type="string", variables=[["rows", "item"]])
        edge("start", "rows")
        edge("rows_start", "columns")
        edge("columns_start", "pick")
        end("rows", "output", "array")
        answer = [[item] * len(values["inner"]) for item in values["outer"]]
        visible = "\n".join(f"- {row}" for row in answer)
    elif name == "streams":
        node("answer", "answer", answer=" / ".join(["{{#start.query#}}"] * 32))
        edge("start", "answer")
        answer = visible = " / ".join([values["query"]] * 32)
    else:
        raise ValueError(name)
    return {
        "name": name,
        "graph": json.dumps({"nodes": nodes, "edges": edges}, sort_keys=True, separators=(",", ":")),
        "inputs": values,
        "answer": answer,
        "visible": visible,
        "concurrency": 4 if name == "streams" else 1,
        "workers": 2,
    }


def python_cell(job):
    from graphon.dsl import SlimDslNodeFactory
    from graphon.dsl.entities import DslCredentials
    from graphon.engine import Engine
    from graphon.engine.filter import (
        EngineEventFilterContext,
        ResponseStreamFilter,
        filter_engine_events,
    )
    from graphon.engine_events import GraphRunSucceededEvent, NodeRunStreamChunkEvent
    from graphon.graph import Graph
    from graphon.runtime import InitParams, RuntimeState, VariablePool

    credentials = DslCredentials()
    parsed = json.loads(job["graph"])

    def sample(_):
        started = time.perf_counter_ns()
        variables = VariablePool()
        for key, value in job["inputs"].items():
            variables.add(["start", key], value)
        state = RuntimeState(workflow_id="bench", variable_pool=variables, start_at=time.perf_counter())
        graph = json.loads(job["graph"]) if job["name"] == "cold" else parsed
        params = InitParams(workflow_id="bench", graph_config=graph, run_context={}, call_depth=0)
        factory = SlimDslNodeFactory(graph, params, state, credentials, [])
        plan = Graph.init(graph_config=graph, node_factory=factory, root_node_id="start")
        first = done = 0
        if job["name"] != "cold":
            runner = Engine(graph=plan, runtime_state=state, workers=job["workers"])
            events = filter_engine_events(
                runner.run(),
                context=EngineEventFilterContext.from_engine(runner),
                filters=[ResponseStreamFilter()],
            )
            chunks = []
            terminal = None
            for event in events:
                if isinstance(event, NodeRunStreamChunkEvent) and event.chunk:
                    if not first:
                        first = time.perf_counter_ns() - started
                    chunks.append(event.chunk)
                if isinstance(event, GraphRunSucceededEvent):
                    done = time.perf_counter_ns() - started
                    terminal = event.outputs
            elapsed = time.perf_counter_ns() - started
            if not terminal or terminal.get("answer") != job["answer"] or "".join(chunks) != job["visible"]:
                raise ValueError((terminal, chunks))
        else:
            elapsed = time.perf_counter_ns() - started
        return elapsed, first, done

    with ThreadPoolExecutor(max_workers=job["concurrency"]) as pool:
        list(pool.map(sample, range(job["warmup"])))
        started = time.perf_counter_ns()
        records = list(pool.map(sample, range(job["samples"])))
        elapsed = time.perf_counter_ns() - started
    peak = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
    print(json.dumps({"records": records, "elapsed": elapsed, "peak": peak}))


def summarize(raw, job, runtime, digest):
    data = json.loads(raw)
    samples = len(data["records"])
    if samples != job["samples"]:
        raise ValueError("missing samples")
    duration, first, terminal = (sorted(col) for col in zip(*data["records"], strict=True))
    if min(duration) <= 0 or (job["name"] != "cold" and min(first + terminal) <= 0):
        raise ValueError("missing completion or visible chunk")

    def percentile(series, p):
        return round(series[math.ceil(len(series) * p) - 1] / 1e6, 6)

    return {
        "name": job["name"],
        "runtime": runtime,
        "workload_sha256": digest,
        "concurrency": job["concurrency"],
        "samples": samples,
        "failures": 0,
        "per_second": round(samples * 1e9 / data["elapsed"], 2),
        "p50_ms": percentile(duration, 0.50),
        "p95_ms": percentile(duration, 0.95),
        "first_p50_ms": percentile(first, 0.50) if max(first) else None,
        "first_p95_ms": percentile(first, 0.95) if max(first) else None,
        "terminal_p50_ms": percentile(terminal, 0.50) if max(terminal) else None,
        "terminal_p95_ms": percentile(terminal, 0.95) if max(terminal) else None,
        "peak_mib": round(data["peak"] / (2**20 if sys.platform == "darwin" else 1024), 2),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--samples", type=int, default=500)
    parser.add_argument("--warmup", type=int, default=20)
    parser.add_argument("--python-cell", action="store_true", help=argparse.SUPPRESS)
    args = parser.parse_args()
    if args.python_cell:
        python_cell(json.load(sys.stdin))
        return
    if args.samples < 1 or args.warmup < 1 or version("graphon") != "0.10.0":
        parser.error("positive sample and warmup counts and graphon==0.10.0 are required")
    if sys.platform not in ("darwin", "linux"):
        parser.error("peak RSS reporting supports Linux and macOS")
    results = []
    host = {
        "os": f"{platform.system()} {platform.release()} {platform.machine()}",
        "logical_cpus": os.cpu_count(),
        "python": platform.python_version(),
        "graphon": version("graphon"),
        "go": subprocess.check_output(["go", "version"], text=True, cwd=HERE).strip(),
        "workers_per_run": 2,
        "warmup_per_cell": args.warmup,
    }
    with tempfile.TemporaryDirectory() as tmp:
        binary = str(Path(tmp) / "bench")
        subprocess.run(["go", "build", "-o", binary, "."], cwd=HERE, check=True)
        for name in ("cold", "hot", "fanout", "nested", "streams"):
            job = workload(name) | {"warmup": args.warmup, "samples": args.samples}
            payload = json.dumps(job, sort_keys=True).encode()
            digest = hashlib.sha256(payload).hexdigest()
            for runtime, cmd in (
                ("python", [sys.executable, "-B", __file__, "--python-cell"]),
                ("go", [binary]),
            ):
                env = os.environ | {"PYTHONHASHSEED": "0", "GOMAXPROCS": str(os.cpu_count())}
                raw = subprocess.check_output(cmd, input=payload, env=env, timeout=600)
                results.append(summarize(raw, job, runtime, digest))
                print(f"{name} / {runtime} completed", file=sys.stderr)
    print(json.dumps({"environment": host, "results": results}, indent=2))


if __name__ == "__main__":
    main()
