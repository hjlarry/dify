# Workspace rollout on Dify 1.21.1

The optional [Compose overlay](docker-compose.dual.yaml) runs the unchanged
1.21.1 API and Celery processes beside the Go API and worker. The base stack
still runs Go alone. Start on an isolated restore of **the complete Python
1.21.1 database** at Alembic revision `2c85aed4013a`. For a test database
maintained through manual SQL, follow the [review and pinning procedure](../go-api/migrations/README.md#coexistence-with-a-manually-maintained-test-database).
A fresh Go install has
a smaller schema and cannot serve the original application.

## Prepare the deployment

1. Back up the database and storage together. Reuse the existing PostgreSQL,
   Redis, storage, tenant private keys, `SECRET_KEY`, password pepper, plugin
   keys, cookie settings and public origins. Check the rendered service
   environments privately. The two runtimes must use the same database and
   Redis key prefix. Preserve any custom broker URL on the classic services.
2. Use one ingress for Web, Console, Service API, WebApp, MCP and triggers.
   Rebuild Web from this branch. Keep API ports private. The template uses
   standard nginx 1.27.3 or later with `http_auth_request_module` and Docker
   DNS. It renders the private routing header under a temporary filesystem.
3. Stop the previous Beat instance before starting the overlay. Drain old
   worker replicas before replacing them. Keep a single set of consumers
   for the classic queues. Never run pause import or the standalone upgrade
   during coexistence.

Run from `docker/` after configuring the normal environment files. Supply a
dedicated 32–128 character base64url or hex routing key via the deployment
secret manager. For an isolated rehearsal, keep this shell open and use the
same key for every command. The project-wide `.env` file is shared with
other services and should not contain the routing key.

```sh
export DIFY_DUAL_ROUTE_KEY="$(openssl rand -hex 32)"
export COMPOSE_FILE=docker-compose.yaml:docker-compose.dual.yaml
docker compose config --quiet
docker compose build migrate api worker web
docker compose run --rm migrate -mode coexist
docker compose run --rm migrate -mode check-coexist
docker compose up -d
docker compose ps --all
docker compose exec -T nginx nginx -t
```

The migration checks the full schema and defers the one-time document
takeover. Classic workers finish indexing their own documents. Only
`classic_beat` schedules shared jobs. The Go worker still processes work
submitted to its queues and recovers interrupted Go trigger deliveries.
The overlay sets `ENABLE_WORKFLOW_SCHEDULE_POLLER_TASK=false` on that worker.
The shared `DIFY_ENGINE_ROUTE_KEY` also disables duplicate scheduling if a
stale poller setting is present.

The workspace switch affects new requests. The producer owns each queued job
through completion, including retries and cancellation.

| Work | Submitted by Go | Submitted by classic |
| --- | --- | --- |
| Legacy knowledge indexing and maintenance | Go worker, `go_knowledge_jobs` | Python worker, Celery |
| Asynchronous workflows and message tasks | Go worker, `go_workflow_jobs` and `go_message_tasks` | Python worker, Celery |
| Agent Calls | Go worker, `go_agent_call_jobs` | Python worker, Celery recovery |
| External Agent requests | Go worker, `external_agent_commands` with `go_ready` and `go_leased` | Classic External Agent worker with `ready` and `leased` |

Both backends store Agent Call history in `agent_calls`. A new Go call reserves
its wakeup in the same transaction and keeps the classic `next_poll_at` in the
future until completion. Never reset this column to move work across engines.
The classic scheduler continues to handle shared periodic jobs. KnowledgeFS
runs as a separate service in both configurations.

### External Agents

The existing Web client can use External Agents on either backend. The
workspace feature `enable_external_agents` advertises the routes. Execution
uses the separate `EXTERNAL_AGENTS_ENABLED` setting, off by default in
1.21.1. Set it consistently on both APIs and workers before enabling calls.
Use the same tenant keys and storage. Never copy credentials into a workflow
DSL or edit job states to transfer work. To disable new admissions while
finishing pending jobs, set `EXTERNAL_AGENTS_DRAIN_WHILE_DISABLED=true`
and leave the original consumers online until their jobs finish.

On a shared database, confirm that all 17 existing External Agent tables
are present before applying 024 and that outstanding calls on an older Go
worker have finished before applying 025. The [migration notes](../go-api/migrations/README.md)
describe how the separate recovery table avoids taking classic jobs.
Use the [browser check](../go-api/internal/acceptance/web/README.md) to
open the same asset and its monitoring page across a switch. A successful
capabilities response alone does not establish remote provider availability.

## Switch and verify

A workspace owner or admin can choose the version in workspace settings.
The gateway always sends `/console/api/workspaces/current/engine-preference`
to Go. The setting is stored in `go_tenant_engine_preferences`. An update
includes the observed workspace ID to reject a save after a workspace switch.
Check the pending approval count and finish outstanding approvals in their
original runtime. Open event streams continue on the selected upstream.
The switch does not move running jobs or translate suspended execution state.

An open workflow keeps its current editor when workspace features refresh.
If another manager switched versions, a banner asks the author to save
before reloading. New requests, including saves, use the current upstream.
Resolve any draft conflict before reloading.

The gateway makes a bodyless request to the private Go resolver. An unknown
owner, invalid response or routing timeout (50 ms read timeout) selects
Python. The actual upstream authenticates the request again. A failed
business request is never replayed against the other runtime. The original
WebApp passport preflight path is translated on the classic side.

Check `X-Dify-Engine` on the authenticated profile, features, and a workflow
invocation with an application API key from the same workspace. Switch back
and repeat without signing in. Test a key from another workspace too.
Access to the switch is controlled by the deployment setting
`NEXT_PUBLIC_ENABLE_WORKSPACE_ENGINE_SWITCH`. The selected experience comes
from the authenticated features response.

## Choose an editor and check a draft

Both versions share the 1.21.1 workflow and chatflow editor. In dual mode,
Go advertises `enable_workflow_v2_studio` to open the compact canvas. Classic
and standalone deployments keep the classic layout. Open the same workflow
in both versions and check the following.

1. On Go, check that the steps line up in rows and columns. Select a step
   to edit it in the usual panel. Open an iteration or loop to edit its
   children in a dialog. Insertion, wiring, undo, testing and publishing use
   the existing editor controls.
2. Change a prompt and wait for autosave. A normal configuration edit
   preserves the original positions, viewport and other fields. Dragging
   main-canvas cards changes only the layout in this browser. Closing a
   container resets its internal layout. New steps get classic coordinates
   when saved.
3. Run the draft, inspect the trace and switch back to classic. Confirm
   that the prompt is present and the published app still uses the previous
   version until you publish. If a save returns 409, resolve the conflict
   first. Discarding local edits reloads the newer draft.

Before adding a cohort, run the [switch, capability and editor checks](../go-api/internal/acceptance/web/README.md#dual-workspace-switch)
in a disposable environment. Confirm that the original canvas can reopen
edits and that an existing Service API key works in both directions.

## Roll out or return to classic

Use the application's Redis database. Prepend `REDIS_KEY_PREFIX:` to each
key if a prefix is configured. Keep the incident override in the deployment
runbook as Redis loss removes temporary overrides. Explicit preferences
survive in PostgreSQL.

| Key | Effect |
| --- | --- |
| `engine_route:kill_switch` | Set to `python` to force new requests to classic. Delete to restore saved choices. |
| `engine_route:rollout_percent` | Integer from 0 to 100. A stable workspace bucket selects Go for workspaces without a saved preference. Delete to default to classic. |
| `engine_route:tenant:<uuid>` | Managed ten-minute cache. Use the preference API for changes. |

For a permanent Go cutover, first stop new classic work, drain Celery and
complete the [cutover checks](../go-api/README.md#rehearse-an-upgrade-and-rollback).
Remove the dual overlay and route key, then run the explicit standalone
`upgrade` and `check` described in the [migration guide](../go-api/migrations/README.md).
Starting the base stack alone before this point fails the deferred migration
check. A full restoration of the previous deployment also requires the
original Web client and a consistent backup.

## Local checks

```sh
python3 -m unittest discover -s tests -p 'test_*.py'
python3 tests/dual_gateway.py
```

The first command renders copied Compose inputs. The second starts a local
nginx with two loopback HTTP fixtures. It checks header isolation, method and
body preservation, fallback and error handling. It also holds an SSE request
open on Go, switches the next request to classic and verifies that the first
stream finishes on Go. Neither command starts the full application stack.
