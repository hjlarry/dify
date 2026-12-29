# Dify 1.21.1 reference inventory

Use the API checkout at `59bbccaa06b23ffe56217a00dce158bc640de818` and its locked Python environment. From `go-api/`, run

```sh
for edition in COMMUNITY CLOUD ENTERPRISE; do
  ../api/.venv/bin/python -I -B internal/acceptance/reference/inventory.py ../api --edition "$edition" || exit 1
done
go test -count=1 -run '^TestReferenceInventory$' ./internal/acceptance
```

The offline check creates an empty working directory, clears application configuration, rejects socket connections, loads the Flask registrations including metrics and optional docs, and registers tasks without running them. It compares the Celery registry with decorated functions under `tasks` and `schedule`, including lazy imports. Optional features are enabled for discovery only. The reference tool and its fixtures are never needed by the deployment.

Each tab-separated file in [testdata/surface](../testdata/surface/) contains one record per line, in sorted order.

- `routes.tsv` gives method, rule, handler and Flask endpoint. It excludes implicit HEAD and OPTIONS and the Flask development static handler. All three editions register the same 1,754 combinations with these flags.
- `tasks.tsv` gives name, module, callable and declared queue (`-` means unspecified). The 141 task names are shared. The Cloud queues for the three plan-specific workflow tasks are `workflow_sandbox`, `workflow_professional` and `workflow_team`. Other editions use `workflow`.
- `schedules.tsv` gives schedule name, task, default cadence, and JSON containing options and keyword arguments. Only Community has the heartbeat entry, so Cloud and Enterprise register 54 of 55 schedules.

The snapshots include removed features and external services. Registration counts measure the reference surface only. A working replacement still needs successful requests, side-effect and access checks, worker execution and restart tests. To reproduce the snapshots in a separate checkout for comparison, append `--write` to the Community invocation.
