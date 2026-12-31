# Dify 1.21.1 Web contracts

Run `pnpm --dir packages/contracts gen-api-contract` from the repository root.
The command rebuilds the client from the checked-in [Go OpenAPI documents](../../go-api/internal/platform/httpserver/apidocs/specs)
and a compressed set of 1.21.1 Web definitions. It works without a running
server or Python installation.

The existing client still imports types for retired screens. The supplement
contains only paths and component schemas that were removed or changed by the
scope reduction. Definitions for those names take precedence during client
generation. Review those overlaps when changing a shared operation. For the
live service surface, use the Go documents and the [acceptance inventory](../../go-api/internal/acceptance/testdata/surface).
The API and Worker images never read the client supplement.

## Reproduce the client supplement

Use the [isolated reference checkout](../../go-api/README.md#reproduce-the-1211-reference)
at `59bbccaa06b23ffe56217a00dce158bc640de818`. From this directory, with
`REFERENCE_API` set to that checkout's absolute `api` path, run

```sh
spec_dir=$(mktemp -d)
for name in swagger fastopenapi; do
  "$REFERENCE_API/.venv/bin/python" -B "$REFERENCE_API/dev/generate_${name}_specs.py" --output-dir "$spec_dir"
done
node scripts/export-api-specs.mjs --refresh-from "$spec_dir"
CI=true pnpm gen-api-contract
git diff --exit-code -- generated/api
```

The refresh verifies all six merged documents against the reference before
writing `scripts/web-1.21.1.json.gz`. Use `gzip -dc scripts/web-1.21.1.json.gz | jq`
to inspect its contents. The 1.21.1 client has 244 generated files and 1,231
Console routes.
