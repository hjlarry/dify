# Dify 1.21.1 reference inventory

Use the API checkout at `59bbccaa06b23ffe56217a00dce158bc640de818` and its locked Python environment. From `go-api/`, run

```sh
for edition in COMMUNITY CLOUD ENTERPRISE; do
  ../api/.venv/bin/python -I -B internal/acceptance/reference/inventory.py ../api --edition "$edition" || exit 1
done
go test -count=1 -run '^TestReferenceInventory$' ./internal/acceptance
```

The offline check creates an empty working directory, clears application configuration, rejects socket connections, loads the Flask registrations including metrics and optional docs, and registers tasks without running them. It compares the Celery registry with decorated functions under `tasks` and `schedule`, including lazy imports. It also compares the four bundled providers, their nine tool declarations and the original SVG icons. The tool declarations are sorted by name to remove filesystem ordering differences. Optional features are enabled for discovery only. The reference tool and its fixtures are never needed by the deployment.

Each tab-separated file in [testdata/surface](../testdata/surface/) contains one record per line, in sorted order.

- `routes.tsv` gives method, rule, handler and Flask endpoint. It excludes implicit HEAD and OPTIONS and the Flask development static handler. All three editions register the same 1,754 combinations with these flags.
- `tasks.tsv` gives name, module, callable and declared queue (`-` means unspecified). The 141 task names are shared. The Cloud queues for the three plan-specific workflow tasks are `workflow_sandbox`, `workflow_professional` and `workflow_team`. Other editions use `workflow`.
- `schedules.tsv` gives schedule name, task, default cadence, and JSON containing options and keyword arguments. Only Community has the heartbeat entry, so Cloud and Enterprise register 54 of 55 schedules.

The snapshots include removed features and external services. Registration counts measure the reference surface only. A working replacement still needs successful requests, side-effect and access checks, worker execution and restart tests. To reproduce the snapshots in a separate checkout for comparison, append `--write` to the Community invocation.

## Tracking missing handlers

Run `go test -race -v -count=1 -run '^TestReferenceAdmissions$' ./internal/acceptance` with PostgreSQL tools on PATH. It starts a fresh Go API process on isolated storage, signs in an owner and checks that removed Console operations are unavailable even after authentication. The reference policy and explicit controller aliases distinguish removed features from retained methods sharing the same URL. Template browsing stays available through the external catalog. The old installation and recommendation tables stay unused.

For retained routes it uses an anonymous request with a synthetic ID, never following redirects. The check distinguishes built-in 404 and 405 responses from application errors. [unrouted.tsv](../testdata/surface/unrouted.tsv) lists the remaining method and route pairs reaching the built-in fallback, including external integration boundaries. Remove a line when adding the corresponding handler and its functional tests. The test fails both for a newly missing route and for a stale entry.

A wildcard handler, access denial or resource-specific 404 can pass this first check. Match counts are an upper bound. Review authenticated behavior, responses and effects separately. Any outstanding gaps block retirement.
