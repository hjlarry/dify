# KnowledgeFS contract pin

KnowledgeFS runs in its own service. This directory records the external
contract used by the Go API, Worker and their adapters. For a normal check,
run the following command from `go-api/` without a KnowledgeFS checkout.

```sh
go test -count=1 ./knowledge-fs-contract
```

The check verifies the seven SHA-256 digests in [the schema-6 lock](../knowledge-fs-contract.lock.json),
the source commit and tree, and the Capability v2 profile and signed test
vector. It compares the Dify product manifest with the OpenAPI document,
capability policy and Go operation registry. The 132 product operations
include 131 interactive or service operations and one workflow-only retrieval
report. Freeze and activation stay internal. The separate
[engine checks](../README.md#optional-knowledgefs-background-jobs) require a running
test environment.

## Review an upstream change

Prepare a clean KnowledgeFS checkout with its own locked Node and pnpm
dependencies installed. Review the upstream changes and update the product
manifests and Go registry together if needed. Then run

```sh
go test -count=1 ./knowledge-fs-contract -args -refresh-from=/absolute/path/to/knowledge-fs
go test -count=1 ./knowledge-fs-contract
```

The opt-in refresh runs both upstream export scripts in the specified checkout,
reads its two authorization artifacts and checks the commit and clean state
before and after export. The candidate must pass the same operation and
signature checks before replacing the snapshot and lock. Review the resulting
diff and commit the files together.
