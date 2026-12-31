# Debugging with VS Code

The [launch template](launch.json.template) attaches Delve to a running Go
API or Worker. Using the normal launch scripts keeps middleware settings,
storage and secrets consistent with the [backend guide](../go-api/README.md).

1. Install the Go extension (`golang.go`) and its Delve debugger.
2. Prepare a fresh environment with `make dev-setup`. For an existing
   installation, follow the upgrade guide first.
3. Run `./dev/start-api` and `./dev/start-worker` in separate terminals.
   To disable compiler optimizations, prefix either command with
   `GOFLAGS='"-gcflags=all=-N -l"'`.
4. Merge the template into `.vscode/launch.json`. Run **Go: Attach to Dify API
   or Worker** and choose the process under `go-api/bin/`.

Start the frontend separately using the [frontend guide](../web/README.md).

## TypeScript

Install the TypeScript 7 extension (`TypeScriptTeam.native-preview`), then copy
`settings.example.json` to `settings.json`, or merge its two `js/ts.*` settings into
your existing configuration. Accept the editor prompt to use the workspace compiler,
which is the tsrs version Vite+ ships. Its `tsdk` directory supports macOS and Linux;
on Windows, remove `js/ts.tsdk.path` to use the extension's bundled compiler.
Local `settings.json` remains ignored.
