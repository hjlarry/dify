#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."

export COREPACK_ENABLE_DOWNLOAD_PROMPT=0
corepack enable
make prepare-web
pipx install uv

# Reuse the same environment and migration steps as a native checkout.
printf '\nDIFY_DEV_ROOT=%q\n' "$PWD" >> "$HOME/.bashrc"
cat >> "$HOME/.bashrc" <<'EOF'
alias start-api='"$DIFY_DEV_ROOT/dev/start-api"'
alias start-worker='"$DIFY_DEV_ROOT/dev/start-worker"'
alias start-web='"$DIFY_DEV_ROOT/dev/start-web"'
alias start-web-prod='cd "$DIFY_DEV_ROOT/web" && pnpm build && pnpm start'
alias start-containers='make -C "$DIFY_DEV_ROOT" prepare-docker prepare-api'
alias stop-containers='make -C "$DIFY_DEV_ROOT" dev-clean'
EOF
