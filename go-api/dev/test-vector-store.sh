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
  docker run -d --name "$name" -p "127.0.0.1:$VDB_TEST_PORT:$target" "$@"
  trap 'docker rm --force --volumes "$name" >/dev/null' EXIT
}

is_ready() {
  case "$VDB_TEST_DRIVER" in
    pgvector|pgvecto-rs)
      docker exec "$name" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1
      ;;
    milvus)
      curl --noproxy 127.0.0.1 --fail --silent --max-time 3 -H 'Authorization: Bearer root:Milvus' \
        -H 'Content-Type: application/json' -d '{}' "$url/v2/vectordb/collections/list" | grep -E '"code": *0[,}]' >/dev/null
      ;;
    oceanbase)
      docker exec "$name" obclient -h127.0.0.1 -P2881 -uroot@test -p"$VDB_TEST_KEY" -e 'SELECT 1' >/dev/null 2>&1
      ;;
    *)
      curl --noproxy 127.0.0.1 --fail --silent --max-time 3 "$url$health" >/dev/null
      ;;
  esac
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
  elasticsearch)
    start_vector_store 9200 -m 2600M -e discovery.type=single-node -e xpack.ml.enabled=false \
      -e xpack.security.enabled=false -e 'ES_JAVA_OPTS=-Xms512m -Xmx512m' \
      docker.elastic.co/elasticsearch/elasticsearch:8.14.3
    health='/_cluster/health?wait_for_status=yellow&timeout=2s'
    ;;
  milvus)
    # Embedded etcd and local storage run within this one disposable container.
    start_vector_store 19530 -m 3900M -e DEPLOY_MODE=STANDALONE -e ETCD_USE_EMBED=true -e ETCD_DATA_DIR=/var/lib/milvus/etcd \
      -e ETCD_CONFIG_PATH=/tmp/embedEtcd.yaml -e COMMON_STORAGETYPE=local \
      --entrypoint /bin/sh milvusdb/milvus:v2.6.3 -c '
        printf "%s\n" "listen-client-urls: http://127.0.0.1:2379" \
          "advertise-client-urls: http://127.0.0.1:2379" "quota-backend-bytes: 268435456" \
          "auto-compaction-mode: revision" "auto-compaction-retention: \"1000\"" > /tmp/embedEtcd.yaml
        exec milvus run standalone'
    ;;
  couchbase)
    start_vector_store 8091 -m 4096M couchbase/server:enterprise-7.6.8
    health=/pools
    ;;
  oceanbase)
    start_vector_store 2881 -m 7350M --cpus 4 -e OB_SERVER_IP=127.0.0.1 -e MODE=mini \
      -e OB_TENANT_PASSWORD="$VDB_TEST_KEY" -e OB_SYS_PASSWORD="$VDB_TEST_KEY" -e OB_CLUSTER_NAME=dify \
      -e OB_DATAFILE_SIZE=6G -e OB_LOG_DISK_SIZE=8G -e OB_MEMORY_LIMIT=6G \
      -e OB_TENANT_MEMORY_SIZE=3G -e OB_TENANT_LOG_DISK_SIZE=3G \
      --entrypoint /bin/bash oceanbase/oceanbase-ce:4.3.5-lts /root/boot/start.sh
    ;;
  pgvecto-rs)
    start_vector_store 5432 -e POSTGRES_PASSWORD="$VDB_TEST_KEY" tensorchord/pgvecto-rs:pg16-v0.3.0
    ;;
  pgvector)
    start_vector_store 5432 -e POSTGRES_PASSWORD="$VDB_TEST_KEY" pgvector/pgvector:pg16
    ;;
  *)
    echo "Unknown vector store $VDB_TEST_DRIVER" >&2
    exit 2
    ;;
esac

deadline=$((SECONDS+300))
until is_ready; do
  if (( SECONDS >= deadline )) || [[ $(docker inspect -f '{{.State.Running}}' "$name") != true ]]; then
    echo "$VDB_TEST_DRIVER did not become ready" >&2
    docker logs "$name" 2>&1 | tail -40 >&2
    exit 1
  fi
  sleep 1
done

case "$VDB_TEST_DRIVER" in
  couchbase)
    cli=(docker exec "$name" /opt/couchbase/bin/couchbase-cli)
    "${cli[@]}" cluster-init -c 127.0.0.1 --cluster-username Administrator --cluster-password "$VDB_TEST_KEY" \
      --services data,index,query,fts --cluster-ramsize 768 --cluster-index-ramsize 512 \
      --cluster-fts-ramsize 768 --index-storage-setting default
    "${cli[@]}" bucket-create -c 127.0.0.1 -u Administrator -p "$VDB_TEST_KEY" \
      --bucket dify --bucket-type couchbase --bucket-ramsize 256 --bucket-replica 0 --wait
    VDB_TEST_COUCHBASE_IP=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name")
    export VDB_TEST_COUCHBASE_IP
    ;;
  oceanbase)
    docker exec "$name" obclient -h127.0.0.1 -P2881 -uroot@test -p"$VDB_TEST_KEY" -e 'CREATE DATABASE dify_interop'
    ;;
esac

go test -race -count=1 -timeout=5m ./internal/knowledge/adapter/testdata/interop -run '^TestNativeVectorStore$'
