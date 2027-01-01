# Installing and upgrading PostgreSQL

Use a dedicated PostgreSQL database with the public schema, the uuid-ossp
extension (or permission to install it), and a role that can create tables
and indexes. Test the upgrade on a restored copy first. All commands read
`DATABASE_URL` from the environment. Run from `go-api/`.

```sh
go build -o /tmp/dify-migrate ./cmd/migrate
/tmp/dify-migrate -mode install     # new, empty database only
/tmp/dify-migrate -mode check
```

For a dual deployment, start with the full 1.21.1 database migrated by
Python. Both variants have the same Alembic revision. The standalone Go
schema lacks tables needed by classic setup and fails the coexistence
preflight. For the full database, use `-mode coexist` and
`-mode check-coexist`. The ledger pins the checksum of
`002_resume_knowledge.sql` under its `.deferred` name so Python can finish
indexing. A standalone check or install refuses that pending adoption.
After draining the Python workers and removing `DIFY_ENGINE_ROUTE_KEY`,
run `-mode upgrade` once to adopt remaining work and then `-mode check`.
Starting the two runtimes again does not repeat an already completed adoption.

An existing 1.21.1 installation must already be at Alembic revision
`2c85aed4013a`. Drain old consumers and scheduled work before running
`/tmp/dify-migrate -mode upgrade` followed by `/tmp/dify-migrate -mode check`.
Keep a consistent backup of PostgreSQL and object storage, including the tenant
private keys. Preserve the original secret key, password pepper and storage
root. Keep production traffic off until the separate pause import and
cutover checks in [GRAPHON.md](../spec/GRAPHON.md) pass.

The runner holds a transaction-scoped advisory lock. It rejects unknown
versions, unrelated databases and divergent migration histories.
It applies the numbered SQL files in order and records their SHA-256 digests.
The transaction includes document job adoption in migration 002. A failed
attempt rolls back all of its changes. Fix the error and rerun the same
command. A restart verifies completed migrations without repeating adoption.
Do not run individual statements from the SQL files in autocommit mode.

An upgrade keeps existing rows and does not load the installation DDL. It
does not read broker messages or consume old task queues. Before reopening
writes, a rollback can restore the coordinated backup with Go workers stopped.
After reopening writes, drain and reconcile work and preserve new data
before switching versions. Restoring an old backup at that point would lose
new writes.

## Reproducing the installation DDL

Use the source commit in `spec/TASKS.yaml` and a new private PostgreSQL 16
database. Run the original API's migrations there through revision
`2c85aed4013a` without starting any web or worker processes. Point the
PostgreSQL client environment at that disposable database and run

```sh
uv run --no-project --with pyyaml==6.0.3 python -B migrations/reference/schema.py > /tmp/dify-install.ddl
cmp migrations/1.21.1.ddl /tmp/dify-install.ddl
go test -race -count=1 ./internal/acceptance -run '^TestFreshStartAndUpgrade$'
```

The extraction uses the schema only, excludes retired tables and inserts
the migration revision. The test installs the release DDL on an isolated
socket and prepares the generated SQL against it. The smaller
`spec/schema.sql` and `internal/repo/sqlc/legacy.sql` serve sqlc only.
The extraction script, the Python API and its migrations are unnecessary at
deployment time.
