#!/bin/sh
# Run once in go-api/ for a disposable local installation.
set -eu
set -C
umask 077
test -f .env.example
command -v openssl >/dev/null
if test -e .env || test -L .env; then
    echo "Refusing to replace .env" >&2
    exit 1
fi
while IFS= read -r line; do
    case "$line" in
        POSTGRES_PASSWORD=|REDIS_PASSWORD=|SECRET_KEY=|PLUGIN_DAEMON_KEY=|INNER_API_KEY_FOR_PLUGIN=|CODE_EXECUTION_API_KEY=|QDRANT_API_KEY=)
            value=$(openssl rand -hex 32)
            printf '%s%s\n' "$line" "$value" ;;
        *) printf '%s\n' "$line" ;;
    esac
done < .env.example > .env
