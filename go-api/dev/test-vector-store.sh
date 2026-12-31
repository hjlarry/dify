#!/usr/bin/env bash
# Run one driver against a new loopback service with no persistent volumes.
set -euo pipefail
cd "$(dirname "$0")/.."

export VDB_TEST_DRIVER=${1:?expected a vector store}
export VDB_TEST_PORT=${VDB_TEST_PORT:-18090}
export VDB_TEST_KEY="dify-vector-test-$$"
name="dify-vector-$VDB_TEST_DRIVER-$$"
url="http://127.0.0.1:$VDB_TEST_PORT"
health=

start_vector_store() {
  local target=$1
  shift
  docker run --rm -d --name "$name" -p "127.0.0.1:$VDB_TEST_PORT:$target" "$@"
  trap 'docker stop "$name" >/dev/null 2>&1 || true' EXIT
}

is_ready() {
  if [[ -n "${health:-}" ]]; then
    curl --noproxy 127.0.0.1 --fail --silent --max-time 3 "$url$health" >/dev/null
  else
    docker exec "$name" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1
  fi
}

case "$VDB_TEST_DRIVER" in
  qdrant)
    start_vector_store 6333 -e QDRANT__TELEMETRY_DISABLED=true langgenius/qdrant:v1.8.3
    health=/readyz
    ;;
  weaviate)
    start_vector_store 8080 -e DISABLE_TELEMETRY=true -e AUTHENTICATION_ANONYMOUS_ACCESS_ENABLED=true \
      -e DEFAULT_VECTORIZER_MODULE=none -e CLUSTER_HOSTNAME=node1 \
      -e PERSISTENCE_DATA_PATH=/var/lib/weaviate semitechnologies/weaviate:1.39.13
    health=/v1/.well-known/ready
    ;;
  chroma)
    start_vector_store 8000 -e ANONYMIZED_TELEMETRY=false ghcr.io/chroma-core/chroma:0.5.20
    health=/api/v1/heartbeat
    ;;
  pgvector)
    start_vector_store 5432 -e POSTGRES_PASSWORD="$VDB_TEST_KEY" pgvector/pgvector:pg16
    ;;
  *)
    echo "Unknown vector store $VDB_TEST_DRIVER" >&2
    exit 2
    ;;
esac

deadline=$((SECONDS+120))
until is_ready; do
  if (( SECONDS >= deadline )); then
    echo "$VDB_TEST_DRIVER did not become ready" >&2
    docker logs "$name" 2>&1 | tail -40 >&2
    exit 1
  fi
  sleep 1
done

go test -race -count=1 -timeout=5m ./internal/knowledge/adapter/testdata/interop -run '^TestNativeVectorStore$'
