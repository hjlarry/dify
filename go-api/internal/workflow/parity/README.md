# Graphon 0.10.0 cutover checks

Run `./harness/verify_slice.sh G10` from the Go module. The differential
tests use the locked captures under `testdata/graphon`. They need no running
Python service. For independent regeneration against Dify 1.21.1 see
[testdata/README.md](testdata/README.md). For the paired engine workloads
see [benchmarks/graphon](../../../benchmarks/graphon/README.md).

`TestGraphonDifferentialReplay` accounts for all 59 cases. Six graphs are
rejected at compilation, 45 follow a single execution trace, four stop at
an abort boundary and four cover pause and resumption. The comparison
preserves node and frame lifecycles, ordering dependencies, visible chunks,
variable writes, attempts, errors, counts and observed external calls.
Independent branches may finish in either order.

## Two bounded differences

* In `step_limit` and `stop_active` the Python worker calls the sandbox for
  `after` once beyond the accepted attempts. In `time_limit` and `stop_retry`
  it calls `service` once beyond them. Graphon records no corresponding
  accepted step or output. Go stops before these extra effects. Tests require
  exactly that final extra Python call and compare the entire preceding list.
* In `legacy_resume` the old positional response filter re-emits the accepted
  prefix `opened tool result. `. Go sends only `done approve` on resume.
  The test first checks that the duplicated prefix matches the complete
  prior chunk sequence. Other cases permit no such adjustment.

## Persistence and endpoints

The recovery tests insert matching 1.21.1 PostgreSQL rows and put a real
Graphon v1 pause envelope in isolated storage. They change the current draft,
run the Go worker's check and import commands in separate processes, submit
the form and start a fresh worker. The older positional fixture separately
exercises competing imports and restoration. Fault injection covers a lost
writer, eight redeliveries, a blocked subscriber across a page boundary,
reconnection, stop racing submission and quota accounting with a local port.

`TestWorkflowGraphonBranch` and `TestChatflowGraphonBranch` publish equivalent
fixtures and use app API keys over HTTP. They check the branch decision,
first eligible text before branch completion, exact event order, blocking
results and stored logs. These tests do not replace a deployment rehearsal
on an upgraded database or acceptance through the existing Web client.
