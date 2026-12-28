#!/usr/bin/env bash
# Load the sqlc subset only into an ephemeral PostgreSQL cluster on a private socket.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
for program in initdb pg_ctl postgres psql; do
  command -v "$program" >/dev/null || { echo "Missing $program. Put the PostgreSQL server bin directory on PATH." >&2; exit 1; }
done
unset PGHOSTADDR PGSERVICE PGOPTIONS
dir="$(mktemp -d /tmp/dify-go-schema.XXXXXXXX)"
cleanup() {
  if [[ -f "$dir/data/postmaster.pid" ]]; then
    pg_ctl -D "$dir/data" -m immediate -w stop >/dev/null
  fi
  rm -rf "$dir"
}
trap cleanup EXIT
initdb -D "$dir/data" -U postgres --no-locale -E UTF8 --auth-local=trust --auth-host=reject >/dev/null
pg_ctl -D "$dir/data" -l "$dir/server.log" -o "-h '' -k $dir -p 5432" -w start >/dev/null
query=(psql -X -qAt -h "$dir" -p 5432 -U postgres -d postgres -v ON_ERROR_STOP=1)
if [[ "$("${query[@]}" -c 'SHOW server_version_num')" -lt 180000 ]]; then
  # Reuse the same idempotent UUIDv7 definition as the reference migration.
  sed -n '/^DO \$do\$/,/^\$do\$;/p' ../api/migrations/versions/*-1c9ba48be8e4_*.py | "${query[@]}"
fi
if [[ "$("${query[@]}" -c "SELECT 1 FROM pg_available_extensions WHERE name = 'uuid-ossp'")" == 1 ]]; then
  "${query[@]}" -f spec/schema.sql
else
  echo "uuid-ossp unavailable. Using PostgreSQL gen_random_uuid() for v4 in this disposable cluster only."
  "${query[@]}" -c "CREATE FUNCTION uuid_generate_v4() RETURNS uuid LANGUAGE SQL VOLATILE AS 'SELECT gen_random_uuid()'"
  sed '/^CREATE EXTENSION IF NOT EXISTS "uuid-ossp";$/d' spec/schema.sql | "${query[@]}"
fi
"${query[@]}" <<'SQL'
INSERT INTO dify_setups(version) VALUES ('1.21.1');
INSERT INTO agents(tenant_id, name, description, scope, source)
VALUES (gen_random_uuid(), 'sample', '', 'roster', 'test');
DO $$
BEGIN
    IF (SELECT roster_unique_name FROM agents) IS DISTINCT FROM 'sample' THEN
        RAISE EXCEPTION 'Active roster agent should reserve its name';
    END IF;
    UPDATE agents SET status = 'archived';
    IF (SELECT roster_unique_name FROM agents) IS NOT NULL THEN
        RAISE EXCEPTION 'Archived agent should release its name';
    END IF;
END $$;
SELECT 'Loaded ' || count(*) || ' public tables' FROM pg_tables WHERE schemaname = 'public';
SQL
