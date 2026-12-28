# Graphon Go migration and acceptance

The execution order, dependencies and required test names live in [TASKS.yaml](TASKS.yaml). G00–G10 replace S04–S07. S08 and S09 still own the public Workflow and Chatflow endpoints. The [compatibility contract](COMPATIBILITY.md) and [scope exclusions](FORBIDDEN_SCOPE.yaml) apply throughout.

## Runtime boundary

Use the Graphon 0.10.0 distribution locked by Dify 1.21.1 at the manifest's source commit. A `graphon/` reference in the plan resolves inside that installed distribution. Run `make check-reference` from `go-api/` to verify the versions and paths. A sibling checkout may be at a different revision.

- Embed one Go library under `internal/workflow/engine` in both API and worker. Keep the graph, typed values, scheduling, events, response filtering and checkpoint codecs here. It must run in a Go test without a database, queue, HTTP server, Python interpreter or Dify services.
- Host code registers versioned executors under `internal/workflow/nodes`. Dify supplies model, file, sandbox, retrieval, tool and Agent capabilities. Kernel code never imports the host. Preserve the legacy Agent v2 data format routed to the v1 strategy unless the native `dify_agent` kind selects v2. Apply version fallback only within retained scope.
- The host owns authorization, storage, worker dispatch, quotas, debug views and SSE projections. Workflow, Chatflow, draft runs, single-node debugging, triggers and nested tools use the same execution semantics. Keep KnowledgeFS external. A separate Go module can be evaluated after parity. Phase 1 requires no Graphon service or new deployment unit.

## G00 reference recordings

G00 owns `internal/workflow/parity/testdata/`. Store the test-only recorder, manifest and synthetic cases there. Use the pinned API environment and its `tests/helpers/workflow/table_runner.py` with the existing workflow fixtures. Start with the real graph, node registry and engine. Substitute deterministic responses at external boundaries, including model chunks, tool effects and retrieval. Control time, IDs and completion order where needed. Never make live, billable or customer-facing calls.

Record the source commit, Dify and Graphon versions, graph and input hashes, injected responses, execution controls and expected results. Preserve both the raw engine trace and Dify's filtered output. Include the database pause metadata and object bytes for resume cases. Keep production data, real credentials and runtime dependencies out of the corpus.

Generate twice into temporary directories and compare normalized records. Commit reproducible cases and the command to regenerate them. The G00 Go tests must read the stored corpus offline, reject absent cases or mismatched provenance and demonstrate failure on intentionally corrupted copies. Later slices consume those files read-only. Keep the recording step separate from Go verification so that removing Python at cutover leaves the regression suite usable.

| Case family | Minimum evidence |
| --- | --- |
| Graph construction | A stored version and draft, historical node formats, missing or unknown types, duplicate edge IDs and an edge crossing a container boundary. Record the lifecycle stage at which Python rejects each invalid graph. |
| Branches and variables | A diamond, a skipped subtree feeding a live join, all paths skipped, nested selectors, files, null versus missing, conversation write-back and concurrent runs of the same graph. |
| Control and failure | Retry then success, exhaustion with each error strategy, step and time limits, stop during an active call and retry delay. Record error values, partial success, attempts and usage. |
| Response filtering | Reverse the completion order of parallel LLMs, repeat a selector, skip an Answer and stream inside a loop. Cover the existing issue 170 fixture. Check chunk visibility, final markers and resulting text. |
| Containers and tools | Parallel iterations finish out of order. Cover flattening on and off, failure modes, nested break, a child workflow reusing a parent node ID, hidden steps and recursion limits. |
| Human Input v1 | Pause after visible text and a completed tool call. Resume after a process change. Include parallel forms, a second pause before a join, timeout, an older snapshot lacking filter state and invalid data. |
| Retained node families | Account for each retained type and version from the production registry, including legacy aliases, structured outputs, trigger roots, Agent and knowledge adapters. Assert invocation parameters and returned values. |

## Execution invariants

1. Compile an immutable plan per graph version and entry point. Scope any cache by tenant and graph identity, invalidate changed drafts and never share credentials, node instances, variable values or execution progress between runs.
2. Use a bounded executor and one dispatcher per run to apply state changes. Wait until all incoming edges are decided. A non-root join runs once if any edge is taken. If all edges are skipped, propagate the skip. Track retries per frame and invocation. Keep parent and child limits consistent.
3. Filter by response reachability and template order before exposing chunks. A slow consumer must not grow an unbounded buffer. Preserve visible text and event order across pause. A dropped subscriber must neither cancel nor restart the run. An authorized stop must reach the active worker.
4. Save the runtime, ready work, scoped variables, frame progress, stream position, version, ownership, elapsed budget and usage. Persist the object and database pointer using the existing pause protocol. Keep storage calls outside row locks. On resume, recheck tenant, owner, pause ID, stop flag and status atomically. Only one resume may claim a pause.
5. Track completed effects and terminal writes across redelivery. When a remote effect has an unknown outcome, use the provider's idempotency or reconciliation contract if available. Without one, surface the uncertainty and prevent blind replay. Never infer exactly-once tool execution from queue delivery alone.

## G10 comparison and S14 cutover

- Replay all G00 inputs with the same external responses. Compare node identities, selected and skipped paths, attempts, typed inputs and outputs, variable writes, terminal status, errors, effects, usage and quota operations. Check dependency order and per-frame lifecycles. Allow independent workers to finish in either order. Normalize generated IDs consistently across references and exclude only declared volatile fields.
- Exercise authenticated S08 and S09 runs with equivalent fixtures. Check filtered text, SSE sequence, blocking output, first eligible chunk, final result and logs. The existing synthetic SSE fixtures test serialization only. Inject duplicate task delivery, subscriber loss, slow consumers, concurrent stop and resume, and a worker restart. A Python pause must complete on a fresh Go worker with the original version, no duplicate text, tool effect or settlement.
- Benchmark cold compilation, hot reuse, short-node fan-out, nested iteration and concurrent streams on identical inputs and resource limits. Record workload, concurrency, sample count, throughput, p50/p95 latency, time to first chunk, peak memory and failure count. Separate engine overhead from provider time. Report measured results without presupposing a speedup.
- Block retirement on unexplained mismatches, lost work, data races or unhandled pauses. Reconcile pre-cutover queued and active jobs, drain in-flight work safely, verify retained paused records can resume and test with the Python main API, workers and scheduler stopped. Run the existing Web client and check the independent services under S14 before removing the old entrypoints.
