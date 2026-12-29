# Existing Web client acceptance

Run from `go-api/` against a disposable installation on loopback. Use the unchanged Dify 1.21.1 Web build, its installed Playwright dependency and Chromium. The tests use `owner@example.com` with a public test password. Do not point them at a shared installation. The install command requires a completely empty Go installation with the database schema already in place.

| Dependency | Default origin | Override |
| --- | --- | --- |
| Go API | `http://127.0.0.1:55991` | `DIFY_ACCEPTANCE_API` |
| Web | `http://127.0.0.1:55992` | `DIFY_ACCEPTANCE_WEB` |
| Ollama HTTP test process | `http://127.0.0.1:55996` | `DIFY_ACCEPTANCE_OLLAMA` |

1. Start the Go API and worker with isolated PostgreSQL and Redis, the same secret, storage and Plugin Daemon. Initialize the daemon database separately. Use a daemon on the same loopback network as the fixture, with a Python 3.12 plugin runner, uv and a trusted public key for the local package. Keep signature verification enabled.
2. Build the existing Web client from the root of Dify 1.21.1 with `pnpm --dir web build`. Start its production server from `web/` with `HOSTNAME=127.0.0.1 PORT=55992 NEXT_PUBLIC_API_PREFIX=http://127.0.0.1:55991/console/api NEXT_PUBLIC_PUBLIC_API_PREFIX=http://127.0.0.1:55991/api NEXT_PUBLIC_APP_WEB_URL=http://127.0.0.1:55992 CONSOLE_API_URL=http://127.0.0.1:55991 node dist/server/index.mjs`. Set the Go Console and Web URLs to match.
3. Package `models/ollama` from `dify-official-plugins` and sign it using the daemon CLI. The local run used Ollama 1.0.2 at `03dccd17c`. The plugin is real. Only its downstream HTTP service gives fixed chat chunks, token counts and deterministic search vectors.
4. Start `go run ./internal/acceptance/ollama -port 55996` in a separate terminal.

```sh
node internal/acceptance/web/application.mjs install /absolute/path/ollama.signed.difypkg
# Restart both Go processes and use the app ID printed by the first run.
node internal/acceptance/web/application.mjs existing "$APP_ID"
```

Installation drives the setup page, signs in, selects the current workspace through the Console API and installs the package through that same API. It uses the UI for both models, defaults, graph editing, publishing, issuing the key and checking history. It reads the persisted draft before publishing. The fresh editor's initial `draft_workflow_not_exist` response is expected. The Service API invocation has a separate cookie jar. The script prints only the application and run IDs and token count.

The existing mode also accepts an upgraded copy containing the test owner, a published workflow returning the Ollama fixture's text as `answer` and exactly one application key. It creates a run without editing the app, issuing a key or changing the model. The Cloud quota protocol and cross-workspace denial are checked independently by `TestPublishedAppJourney`.
