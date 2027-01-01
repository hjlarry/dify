# Existing Web client acceptance

Run from `go-api/` against a disposable installation on loopback. Use this checkout's Dify 1.21.1 Web build with the guest passport check, its installed Playwright dependency and Chromium. The tests use `owner@example.com` with a public test password. Do not point them at a shared installation. The install command requires a completely empty Go installation with the database schema already in place.

| Dependency | Default origin | Override |
| --- | --- | --- |
| Go API | `http://127.0.0.1:55991` | `DIFY_ACCEPTANCE_API` |
| Web | `http://127.0.0.1:55992` | `DIFY_ACCEPTANCE_WEB` |
| Ollama HTTP test process | `http://127.0.0.1:55996` | `DIFY_ACCEPTANCE_OLLAMA` |

1. Start the Go API and worker with isolated PostgreSQL and Redis, the same secret, storage and Plugin Daemon. Initialize the daemon database separately. Use a daemon on the same loopback network as the fixture, with a Python 3.12 plugin runner, uv and a trusted public key for the local package. Keep signature verification enabled.
2. Build the existing Web client from the same checkout as the Go API with `pnpm --dir web build`. Start its production server from `web/` with `HOSTNAME=127.0.0.1 PORT=55992 NEXT_PUBLIC_API_PREFIX=http://127.0.0.1:55991/console/api NEXT_PUBLIC_PUBLIC_API_PREFIX=http://127.0.0.1:55991/api NEXT_PUBLIC_APP_WEB_URL=http://127.0.0.1:55992 CONSOLE_API_URL=http://127.0.0.1:55991 node dist/server/index.mjs`. Set the Go Console and Web URLs to match.
3. Package `models/ollama` from `dify-official-plugins` and sign it using the daemon CLI. The local run used Ollama 1.0.2 at `03dccd17c`. The plugin is real. Only its downstream HTTP service gives fixed chat chunks, token counts and deterministic search vectors.
4. Start `go run ./internal/acceptance/ollama -port 55996` in a separate terminal.

```sh
node internal/acceptance/web/application.mjs install /absolute/path/ollama.signed.difypkg
# Restart both Go processes and use the app ID printed by the first run.
node internal/acceptance/web/application.mjs existing "$APP_ID"
```

Installation drives the setup page, signs in, selects the current workspace through the Console API and installs the package through that same API. It uses the UI for both models, defaults, graph editing, publishing, issuing the key and checking history. It reads the persisted draft before publishing. The fresh editor's initial `draft_workflow_not_exist` response is expected. The Service API invocation has a separate cookie jar. The script prints only the application and run IDs and token count.

The existing mode also accepts an upgraded copy containing the test owner, a published workflow returning the Ollama fixture's text as `answer` and exactly one application key. It creates a run without editing the app, issuing a key or changing the model. The Cloud quota protocol and cross-workspace denial are checked independently by `TestPublishedAppJourney`.

## Dual workspace switch

Use a disposable [dual deployment](../../../../docker/dual-backend.md) with the
test owner above and a database created by the **original** 1.21.1 Alembic
migrations. Point `DIFY_ACCEPTANCE_API` at its gateway and `DIFY_ACCEPTANCE_WEB`
at the matching Web build. Start with a saved workspace preference and no
operator override. Set `MARKETPLACE_ENABLED=false` on both services for the
isolated run. The browser blocks external sites. The check creates a published workflow with a key, saves
a workspace choice in the browser, and invokes the same workflow from a
separate client on each backend. A third, anonymous browser context keeps
the same WebApp session across both switches. It checks the passport
preflight, execution route and rendered result for each engine. In the Go
editor it renames an output from `echo` to `reply`, saves, and reloads. The
original key must still return `echo` until publication, then only `reply`.
Start on Python to also verify the new output after switching back. The
test returns to the starting version.

```sh
node internal/acceptance/web/dual.mjs
node internal/acceptance/web/approvals.mjs
node internal/acceptance/web/capabilities.mjs
node internal/acceptance/web/external-agents.mjs
```

For `external-agents.mjs`, use an owner or admin in a disposable workspace.
The test switches Go → Python → Go, verifies the selected tab and the actual
backend serving capabilities and the roster, then restores the preference.
With a connected test asset it also verifies the same overview and monitoring
pages on both backends. It never dispatches a task to the remote Agent.

For `approvals.mjs` run both workers, including the classic
`workflow_based_app_execution` queue. It publishes the original v1 approval
fixture once on Python. On each runtime it starts a new run with the same
key, checks the waiting count in settings, cancels the switch and submits
the form. The run must succeed on its original runtime and the count must
return to its starting value before the test switches versions. This does
not transfer a paused run between runtimes.

To exercise workspace isolation, pass the ID of a second disposable workspace
managed by the same test account to `node internal/acceptance/web/dual.mjs "$CONTROL_WORKSPACE_ID"`.
The script creates a published workflow and key in each workspace. It checks
that an old settings tab receives `409 workspace_changed` after changing
workspaces, restores the active workspace and runs both keys after each
version switch. The other workspace keeps its own effective version. Keep
the rollout percentage stable during each run.

The second check creates a text generator on classic and checks read-only
access on Go. It also creates a chat app, follows old links on Go, and checks
the studio, logs, configuration, integration and monitoring requests.
It fails on calls to retired endpoints, unavailable tracing providers,
HTTP errors or uncaught browser errors. It then checks the classic entries
on the same workspace and restores the original choice.

### Cross-version workflow editing

Configure the signed Ollama plugin and default chat model above on the
shared workspace. Run the classic workflow execution worker as well as the
Go worker. The test creates new applications. Use a disposable database.

```sh
node internal/acceptance/web/studio.mjs
```

The test creates a three-node workflow in classic. To reuse an existing
classic draft from `application.mjs`, pass its app ID as the first argument.
The test copies the graph to a fresh app, adds opaque metadata and variables,
then switches the workspace to Go. Both versions use the 1.21.1 editor.
On Go the test checks that each card measures 184 × 64, the model name
stays off the card and the original prompt editor can update the draft.
It compares the entire autosaved graph, features and variables, runs the
draft and checks the three completed steps, token count and LLM output.

The test forces a competing write and verifies that a 409 preserves the
local prompt until the author explicitly discards it. It enables and removes
the temperature override on the default Ollama model and compares the
restored graph. It also creates and publishes a workflow and a chatflow from
blank drafts, checking the chatflow's system variables. All three drafts
must reopen in classic with the same graph and hash. The test verifies the
saved prompts and variable chips and reruns the edited workflow on Python.

Finally, another manager changes the workspace version during an edit.
The test advances the browser clock past the features cache lifetime and
reconnects. The open editor must keep the edit, save through Python and
switch to the classic layout on explicit reload.

### Original Cucumber checks on a running gateway

Use an isolated copy of the [E2E workspace](../../../../e2e/AGENTS.md#commands).
The tests create, publish and delete fixtures. Set `E2E_BASE_URL` and
`E2E_API_URL` to the loopback gateway origin. Set `E2E_ADMIN_EMAIL`,
`E2E_ADMIN_NAME` and `E2E_ADMIN_PASSWORD` for its disposable owner. Enable
`NEXT_PUBLIC_ENABLE_AGENT_V2=true` on Web. The fake model must be reachable
from the plugin daemon. For a native daemon on the same host, set
`E2E_FAKE_MODEL_HOST` and `E2E_FAKE_MODEL_PLUGIN_HOST` to `127.0.0.1`.

Run these commands from the repository root, one at a time, on each
workspace version. Use the same [prepared fixtures](../../../../e2e/AGENTS.md#tags-and-external-runtime)
for both. Invoke Cucumber directly to use the existing gateway and workers.

```sh
pnpm -C e2e exec cucumber-js --config cucumber.config.ts
pnpm -C e2e exec cucumber-js --config cucumber.config.ts --tags '@prepared'
pnpm -C e2e exec cucumber-js --config cucumber.config.ts --tags '@axe'
```

Both layouts run the template, publish, Agent settings, output variable,
route sorting and undo scenarios. The original Cucumber suites use their
own fake model and prepared data. Keep the deterministic chat model for
`studio.mjs` separate from the model used to test Agent decisions.
See [acceptance results](../../../ACCEPTANCE.zh-CN.md#按工作区灰度上线)
for the coverage and external dependencies.

## Upgrade a populated copy

Start with a separate 1.21.1 checkout at `59bbccaa06b23ffe56217a00dce158bc640de818` and its pinned Python dependencies. Use a new, private PostgreSQL 16 database named `go_before_test` migrated to the original Alembic head. Use a disposable Redis on loopback port 55993 with unused databases 8 and 10. Never connect a production broker or a Celery worker to these queues. Run the daemon on 55994 and the model fixture on 55996. This setup step does not require the Web server or Go services.

Set `REFERENCE_API` to the absolute path of that checkout's `api/`, `PKG` to the signed Ollama package and `SCRATCH` to an empty private directory outside both checkouts. Supply the PostgreSQL client environment with a private IP address, test-only credentials, a new `SECRET_KEY` and the local `PLUGIN_DAEMON_KEY`. Run from `go-api/`.

```sh
(
  set -eu
  src="$PWD"
  cd "$SCRATCH"
  env -i PATH="$PATH" HOME="$SCRATCH" LANG=en_US.UTF-8 \
    DB_HOST="$PGHOST" DB_PORT="${PGPORT:-5432}" DB_USERNAME="$PGUSER" DB_PASSWORD="$PGPASSWORD" \
    DB_DATABASE=go_before_test OPENDAL_FS_ROOT="$SCRATCH/go_before_test" \
    SECRET_KEY="$SECRET_KEY" PLUGIN_DAEMON_KEY="$PLUGIN_DAEMON_KEY" \
    "$REFERENCE_API/.venv/bin/python" -I -B "$src/migrations/reference/seed_upgrade.py" \
    "$REFERENCE_API" "$PKG" "$SCRATCH/fixture.json"
  createdb -T go_before_test go_after_test
  cp -a go_before_test go_after_test
)
```

The reference Flask test client sets up the account, plugin, two model credentials and API keys. It pauses an application on a v1 approval form, then publishes the model workflow over that version. The reference indexing task runs synchronously for one document and leaves a second waiting. The private manifest contains **disposable API keys and a form token**. Keep it outside source control and remove the entire test environment afterwards.

Point `DATABASE_URL` at the **copy** and run [upgrade and check](../../../migrations/README.md). Set `OPENDAL_FS_ROOT="$SCRATCH/go_after_test"`, preserve the test secret and daemon data, use a fresh Redis prefix and set `KEYWORD_DATA_SOURCE_TYPE=database`. Leave both Go processes stopped during import. Run these checks within the form's 48-hour lifetime.

```sh
go run ./cmd/worker -pauses check
go run ./cmd/worker -pauses import
go run ./cmd/worker -pauses import
go run ./cmd/worker -cutover database
```

Expect pause counts 1, 1 and 0, then one Go-owned pause and one waiting knowledge job. Start the Go API, worker and Web with the loopback settings above. Run the first check once, restart both Go processes and run the second check.

```sh
node internal/acceptance/web/upgrade.mjs "$SCRATCH/fixture.json"
# Restart the Go API and worker before continuing.
node internal/acceptance/web/upgrade.mjs "$SCRATCH/fixture.json" --after-restart
```

The first run reconnects to the paused stream with the original task and run IDs, then submits the original form. Both checks require duplicate rejection, the approval result from the older graph, a separate model run on the current graph, Web history and two Available documents. Retrieval uses the original dataset key and checks the retained segment ID. Keep the reference API, Celery and scheduler offline. A live cutover also requires reconciliation of the old broker and external side effects.

## Legacy knowledge

Run after the model setup or after the upgrade check. Use a disposable Qdrant server on loopback. Start both Go processes with the same `VECTOR_STORE=qdrant`, `QDRANT_URL`, `QDRANT_API_KEY` and `KEYWORD_DATA_SOURCE_TYPE=database`. The Web form reads the vector store settings even for keyword indexing. The local vector run used Qdrant 1.8.3, the signed plugin and the Ollama fixture above.

```sh
node internal/acceptance/web/knowledge.mjs economy
node internal/acceptance/web/knowledge.mjs high_quality
```

For a shared 1.21.1 deployment, configure the [dual gateway](#dual-workspace-switch)
and start with an **explicit Go choice** for a disposable workspace. Both
APIs and their workers must have the same vector database and credentials.
The dual run used Weaviate 1.39.13 with `WEAVIATE_ENDPOINT`,
`WEAVIATE_API_KEY` and the gRPC endpoint for the classic driver. A successful
readiness probe alone does not verify access to the vector collections.

```sh
node internal/acceptance/web/knowledge.mjs economy --dual
node internal/acceptance/web/knowledge.mjs high_quality --dual
```

These runs change the workspace version for everyone in it. They use
the same dataset and published workflow keys on both backends after the
upload, a segment edit and deletion. They check the engine header, segment
ID, content and citations, and return to Go after each comparison.

Each invocation uploads a fresh TXT file from Web, previews the chunk and waits for the worker to index it. Console requests publish a retrieval workflow and issue scoped keys. A separate client checks both Service API and workflow citations without any Console cookies. Web then edits the chunk in place, including the explicit keyword tags in economy mode. The test verifies the changed text, the same segment ID and the absence of the old match. It deletes the document through Web and verifies that both searches return no results. It revokes the dataset key and leaves the test app, empty dataset and run history in the disposable workspace for inspection. The Go test also covers document replacement with a new segment ID across worker restarts.

```sh
go test -race -count=1 ./internal/acceptance -run '^TestLegacyKnowledgeJourney$'
go test -race -count=1 ./internal/knowledge/... -run '^Test(KnowledgeFSProtocol|KnowledgeSpaceGrantFence|SpacePlans|AgentSpaceIssuance)$'
```

The KnowledgeFS checks use a separate HTTP test server and real PostgreSQL authorization state. They do not start an external KnowledgeFS installation.

## Studio canvas and publication

Run the extra canvas integration check from `go-api/` with the Web checkout's Node dependencies installed and the same PostgreSQL tools as the Go acceptance suite.

```sh
go test -race -tags=webinterop -count=1 -run '^TestStudioFragmentPublication$' ./internal/acceptance
```

The test starts an isolated API and a scripted model. It verifies a preview arrives before the model finishes and feeds the returned changes to the existing Studio unit suite in memory. The client reconstructs the request using `snapshotCanvas` and `privateDraft`, checks it against the server fixture and writes the graph returned by `renderChanges` to a temporary directory. The test then saves this graph, publishes the application, restarts the Go binary, invokes its service API and checks both histories. This check uses the actual canvas functions and a test DOM. It does not exercise interactive browser gestures or a live provider.
