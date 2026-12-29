#!/usr/bin/env bash
# Exercise the actual RBAC HTTP handlers using only an isolated, in-memory
# SQLite database. Run from go-api with the path to the adjacent RBAC clone.
set -euo pipefail
source_dir=${1:?Usage: run.sh /path/to/rbac [git-revision]}
ref=${2:-0529e6715346a857d77a50a0e59be6206bb350d5}
root=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
server=""
cleanup() {
    if [[ -n "$server" ]]; then
        kill -TERM "$server" 2>/dev/null || true
        wait "$server" || true
    fi
    rm -rf "$work"
}
trap cleanup EXIT
mkdir "$work/rbac"
git -C "$source_dir" archive "$ref" | tar -xf - -C "$work/rbac"
cp "$root/testdata/dify_interop_test.go" "$work/rbac/pkg/rbac/data/"
(cd "$work/rbac" && go test -c -o "$work/inner" ./pkg/rbac/data)
RB_READY="$work/address" "$work/inner" -test.run '^TestDifyLiveInner$' -test.v > "$work/inner.log" 2>&1 &
server=$!
for ((i=0; i<200; i++)); do
    [[ ! -s "$work/address" ]] || break
    kill -0 "$server" 2>/dev/null || break
    sleep 0.05
done
if [[ ! -s "$work/address" ]]; then
    cat "$work/inner.log"
    exit 1
fi
cd "$root"
TEST_URL=$(cat "$work/address") go test -race -count=1 -v . || {
    cat "$work/inner.log"
    exit 1
}
