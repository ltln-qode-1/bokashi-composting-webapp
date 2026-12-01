#!/usr/bin/env bash
# Deploy check for the process definitions. Reads the env file given as $1 (default: .env)
# and fails when NOVU_API_URL is not a bare origin (https://host, no path, query or trailing slash).
set -euo pipefail

env_file="${1:-.env}"
[[ -f "$env_file" ]] || { echo "ERROR: $env_file not found" >&2; exit 1; }

url="$(grep -E '^NOVU_API_URL=' "$env_file" | tail -n 1 | cut -d= -f2- || true)"
url="${url%\"}"; url="${url#\"}"

if [[ -z "$url" ]]; then
  echo "NOVU_API_URL unset: notifications use the no-op provider"
  exit 0
fi
if [[ ! "$url" =~ ^https?://[A-Za-z0-9.-]+(:[0-9]+)?$ ]]; then
  echo "ERROR: NOVU_API_URL must be the host only (scheme://host[:port]); remove any path such as /v1" >&2
  exit 1
fi
echo "NOVU_API_URL ok"
