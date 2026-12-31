# Dify 1.21.1 reference inventory

Use the API checkout at `59bbccaa06b23ffe56217a00dce158bc640de818` and its locked Python environment. Set `REFERENCE_API` to its absolute `api/` path as described in the [reference setup](../../../README.md#reproduce-the-1211-reference). From `go-api/`, run

```sh
for edition in COMMUNITY CLOUD ENTERPRISE; do
  "$REFERENCE_API/.venv/bin/python" -I -B internal/acceptance/reference/inventory.py "$REFERENCE_API" --edition "$edition" || exit 1
done
go test -count=1 -run '^TestReferenceInventory$' ./internal/acceptance
```

The offline check creates an empty working directory, clears application configuration, rejects socket connections, loads the Flask registrations including metrics and optional docs, and registers tasks without running them. It compares the Celery registry with decorated functions under `tasks` and `schedule`, including lazy imports. It also compares the four bundled providers, their nine tool declarations and the original SVG icons. The tool declarations are sorted by name to remove filesystem ordering differences. Optional features are enabled for discovery only. The reference tool and its fixtures are never needed by the deployment.

Each tab-separated file in [testdata/surface](../testdata/surface/) contains one record per line, in sorted order.

- `routes.tsv` gives method, rule, handler and Flask endpoint. It excludes implicit HEAD and OPTIONS and the Flask development static handler. All three editions register the same 1,754 combinations with these flags.
- `tasks.tsv` gives name, module, callable and declared queue (`-` means unspecified). The 141 task names are shared. The Cloud queues for the three plan-specific workflow tasks are `workflow_sandbox`, `workflow_professional` and `workflow_team`. Other editions use `workflow`.
- `commands.tsv` records each registered Click path, command or group, callback and declared parameters, including short options, negative switches and prompts. The 47 top-level entries include two groups. With their 34 subcommands there are 79 executable paths. The capture visits the live registry without running any callbacks. It includes retired functionality for comparison. Registration alone gives no evidence that a Go replacement works.
- `schedules.tsv` gives schedule name, task, default cadence, and JSON containing options and keyword arguments. Only Community has the heartbeat entry, so Cloud and Enterprise register 54 of 55 schedules.

The snapshots include removed features and external services. Registration counts measure the reference surface only. A working replacement still needs successful requests, side-effect and access checks, worker execution and restart tests. To reproduce the snapshots in a separate checkout for comparison, append `--write` to the Community invocation.

## Tracking missing handlers

Run `go test -race -v -count=1 -run '^TestReferenceAdmissions$' ./internal/acceptance` with PostgreSQL tools on PATH. It starts a fresh Go API process on isolated storage, signs in an owner and checks that removed Console operations are unavailable even after authentication. The reference policy and explicit controller aliases distinguish removed features from retained methods sharing the same URL. Template browsing stays available through the external catalog. The old installation and recommendation tables stay unused.

For retained routes it uses an anonymous request with a synthetic ID, never following redirects. The check distinguishes built-in 404 and 405 responses from application errors. Every retained method and route pair must reach a handler. The check has no exceptions. An admission probe alone cannot establish correct authorization, successful responses or background processing. Those require the corresponding functional and integration tests.

A wildcard handler, access denial or resource-specific 404 can pass this first check. Match counts are an upper bound. Review authenticated behavior, responses and effects separately. Any outstanding gaps block retirement.

## Running all editions

Run `go test -race -count=1 -v -run '^Test(RetainedSurfaceCoverage|ReferenceAdmissions|RetainedDocumentation|ReferenceInventory|WorkerReconciliation|MaintenanceHelp)$' ./internal/acceptance ./cmd/worker` with PostgreSQL tools on PATH. Each edition boots the production API binary against a separate database seeded with a published workflow and an app-scoped personal token before restart. The test verifies the version, the edition, access to the saved app and the complete live definitions of 154 catalog operations. It checks routing for all 1,359 retained method and path pairs per edition. The shared worker binary also receives the group and subcommand help requests. The Cloud and Enterprise checks use loopback service fixtures.

The anonymous requests detect missing registrations. They cannot establish authorized behavior. For shared dispatchers run the corresponding tests as well, such as `TestConsoleModels`, `TestModelProviderCheckout`, `TestToolCredentialRuntime` and `TestBundledToolCategory` in `internal/provider`, and the OpenAPI and legacy knowledge journeys in `internal/acceptance`.

## Background execution

`workers.tsv` is a reviewed cross-reference, maintained separately from the three generated snapshots. Its columns give the Celery task name, disposition, Go declaration and a related test. An exclusion instead names the exact locked policy ID. Run

```sh
go test -race -count=1 -v ./internal/acceptance -run '^Test(ReferenceInventory|WorkerReconciliation|SpaceOperationQueues)$'
```

The check joins all 141 task names and 55 schedules to their dispositions and verifies source and test declarations. Run the referenced packages for behavioral evidence. One test can exercise several related paths. These counts do not measure branch coverage or guarantee delivery in a live deployment.

* 110 tasks run through Go workers, including 30 scheduled entries. Postgres row claims, Redis leases and periodic reconciliation replace Celery dispatch and acknowledgement. The three Cloud execution queues share the Go workflow worker pool. It claims by due time and run ID with `SKIP LOCKED`. Per-app concurrency and Cloud quota checks still run at admission. There is no dedicated executor capacity per plan. Lease recovery and polling intervals can differ, for example the log export scanner checks for work every second.
* Two tasks use Go workers with the external KnowledgeFS executor. `TestSpaceOperationQueues` checks all 21 scheduled operations against the captured queue, expiry, operation and cadence. Operation readiness depends on the connected runtime, configuration and dependencies.
* Three workflow history writers persist inline. Trace events are recorded in the originating process with separate export retries and durable Agent collection. The pre-cutover broker must still be drained.
* Four registrations are drain-only. Two initial-source preview jobs and the draft-variable file deletion task have no live producer in the pinned release. Current previews use KnowledgeFS source jobs. App removal handles draft file cleanup. The legacy `process_trace_tasks` entry point discards obsolete payloads. Drain those deliveries on the original fleet before cutover.
* The policy removes or defers 21 registrations and four schedules. No Go handler is expected for them.

## Maintenance commands

Run `go test -count=1 -run '^TestMaintenanceHelp$' ./cmd/worker` to compare the worker registry and help output with the pinned Click inventory in both directions. The inventory has 47 roots, including two command groups. The two groups and 78 of 79 leaf commands are retained. The removed application mode's dedicated plugin installer is excluded. Additional operator safeguards are documented in the [deployment guide](../../../README.md#worker-maintenance). A matching name and set of flags establish command availability only. Run the process tests under `internal/acceptance` to exercise changes to operator data.
