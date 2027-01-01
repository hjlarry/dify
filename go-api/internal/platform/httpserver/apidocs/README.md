# API descriptions

The JSON files describe 1,302 operations published by Dify 1.21.1. They are the input for the embedded documentation, independent of the Go handler implementations. Route admission, response parity and end-to-end tests remain separate checks.

To reproduce the export, set `REFERENCE_API` to the absolute path of a 1.21.1 `api/` checkout with its locked `.venv`. Run from `go-api/`:

```sh
go test -count=1 -tags docinterop ./internal/acceptance -run '^TestDocumentationExport$'
```

For a reviewed refresh, append `-args -update-docs`. The exporter registers the reference controllers offline with documentation enabled. It matches methods and paths against the same exclusions as the admission test, narrows shared fields and follows schema references from the retained operations. It preserves model inference modes independently of retired app modes. The ordinary Go suite checks route membership, references and operation count without a Python checkout.

When dual routing is enabled, the Console description also includes the two owner/admin operations and optional feature fields from `workspace_engine.json`. The Web contract generator uses that overlay after restoring its legacy supplement. The private routing subrequest is never a client operation.

## Interactive docs

The embedded archive contains the 26 Swagger UI assets shipped with the locked Flask-RESTX revision `e44a2861b854`. It preserves the original file contents including notices and source maps. Flask-RESTX is distributed under the BSD 3-Clause license in `LICENSE.restx`. Swagger UI and the Droid Sans fonts use the Apache License in `LICENSE.apache`. The bundle's dependency notices are included as `.LICENSE.txt` files. Run `"$REFERENCE_API/.venv/bin/python" -I -B internal/acceptance/reference/swagger_assets.py` from `go-api/` to repackage those assets from the locked environment.

With the sibling Web checkout, its Playwright Chromium and the local test database tools available, run `go test -count=1 -tags webinterop ./internal/acceptance -run '^TestSwaggerUI$'`. The browser test blocks third-party requests. The optional ReDoc viewer at `/fastopenapi/redoc` uses the upstream jsDelivr script and is outside this offline rendering check.
