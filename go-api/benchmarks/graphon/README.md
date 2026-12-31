# Graphon comparison on Dify 1.21.1

Run from `go-api` with Go on PATH and a Python environment containing
`graphon==0.10.0`. The reference environment at commit
`59bbccaa06b23ffe56217a00dce158bc640de818` supplies that package. Set `REFERENCE_API` to the absolute path of its `api/` directory.

```sh
"$REFERENCE_API/.venv/bin/python" -B benchmarks/graphon/measure.py > /tmp/graphon-results.json
```

The runner builds a normal Go binary. Each workload runs in a new process
per language on the same host. Both receive identical JSON bytes, including
inputs, expected text, expected answer, worker count and client concurrency.
The SHA-256 in `results.json` covers those bytes. Both run with all logical
CPUs available, no special affinity or memory cap, two engine workers per run,
and one client except for the four-client stream case. Imported libraries,
builds and process startup are outside the timer. Peak resident memory is the
whole process high-water mark, including startup, imports and warmup.

* **Cold** decodes the graph from JSON, sets up fresh input variables and
  compiles a start, variable aggregator and end. No execution or cache hit.
* **Hot** runs the same definition repeatedly. Graphon reuses parsed
  configuration and creates a fresh factory, runtime state and graph per run.
  Nodes in `Graph.init` are bound to that runtime. Go looks up a published
  plan by revision and content hash and allocates fresh variables and run state.
* **Fan-out** runs 16 independent variable aggregators with one join.
* **Nested** executes four outer iterations, each containing three inner
  iterations. The output is a two-dimensional string array. The check covers
  the formatted stream as well as all twelve result elements.
* **Streams** runs four clients concurrently. Each response contains 32
  references to the same input interleaved with separators. Both implementations
  run the response filter with frame observations enabled.

The reference uses Graphon's built-in `SlimDslNodeFactory` and engine, with
no Dify database, Python API, plugin daemon, model or sandbox calls. The Go
binary uses the production compiler, registry and engine with the same local
nodes. Provider time is zero. These measurements describe engine service
time and cannot predict HTTP, persistence, model or production latency.

Each row uses 20 warmups and 500 samples by default. Every execution checks
the terminal answer and exact concatenation of visible chunks. Compilation
errors, missing output, mismatches or lost samples abort the command with a
nonzero exit. Only complete, zero-failure runs produce a report.

Latency starts when a client starts work, excluding time waiting in the client
queue. First chunk means the first nonempty filtered text. Terminal means
receipt of the success event. Full duration includes exhausting the Python
iterator or returning from Go `Run`, including engine worker cleanup.
Throughput uses batch wall time, including client dispatch and verification.
Percentiles use nearest rank. Timings are in milliseconds and memory is in
MiB. The script supports macOS and Linux.
