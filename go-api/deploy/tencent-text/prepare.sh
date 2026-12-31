#!/bin/sh
# Install only the 1.21.1 Chinese statistics and stop words for Tencent hybrid search.
set -eu
dest=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

check() {
  if command -v sha256sum >/dev/null; then
    printf '%s  %s\n' "$1" "$2" | sha256sum -c -
  else
    printf '%s  %s\n' "$1" "$2" | shasum -a 256 -c -
  fi
}

if [ "$#" -eq 1 ]; then
  cp "$1/bm25_zh_default.json" "$1/stopwords.txt" "$tmp"
elif [ "$#" -eq 0 ]; then
  curl --fail --silent --show-error --max-time 300 \
    https://files.pythonhosted.org/packages/20/81/be13f41706520018208bb674f314eec0f29ef63c919959d60e55dfcc4912/tcvdb_text-1.1.2.tar.gz \
    -o "$tmp/model.tar.gz"
  check d47c37c95a81f379b12e3b00b8f37200c7e7339afa9a35d24fc7b683917985ec "$tmp/model.tar.gz"
  for file in bm25_zh_default.json stopwords.txt; do
    tar -xOf "$tmp/model.tar.gz" "tcvdb_text-1.1.2/tcvdb_text/data/$file" > "$tmp/$file"
  done
else
  echo "usage: $0 [tcvdb_text/data directory]" >&2
  exit 2
fi
check 35acbcd5f3d1c187a9cc042cf161320259303e12f5c953b60befcd21083696ac "$tmp/bm25_zh_default.json"
check ac9f1bab326f45f1dde13b017292ced6a703faefaa6a8fd12fb0cf42a7661589 "$tmp/stopwords.txt"
install -m 644 "$tmp/bm25_zh_default.json" "$tmp/stopwords.txt" "$dest/"
