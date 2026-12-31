#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../go-api"
go mod download
