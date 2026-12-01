#!/bin/sh
# Runs the Go API (127.0.0.1:8080) and the Next.js server (0.0.0.0:$PORT) in one container.
# Migrations run once first. If either process exits, the other is stopped and the
# container exits non-zero. SIGTERM/SIGINT are forwarded to both.
set -u

WEB_PORT="${PORT:-3000}"
API_PORT=8080

echo "entrypoint: running migrations"
if ! PORT="$API_PORT" /usr/local/bin/api migrate; then
  echo "entrypoint: migrations failed" >&2
  exit 1
fi

PORT="$API_PORT" /usr/local/bin/api serve &
api_pid=$!

PORT="$WEB_PORT" HOSTNAME=0.0.0.0 node /app/apps/web/server.js &
web_pid=$!

stop_all() {
  kill -TERM "$api_pid" "$web_pid" 2>/dev/null
  wait "$api_pid" 2>/dev/null
  wait "$web_pid" 2>/dev/null
}

on_signal() {
  echo "entrypoint: signal received, shutting down"
  stop_all
  exit 0
}
trap on_signal TERM INT

while kill -0 "$api_pid" 2>/dev/null && kill -0 "$web_pid" 2>/dev/null; do
  sleep 1
done

if kill -0 "$api_pid" 2>/dev/null; then
  echo "entrypoint: web process exited" >&2
else
  echo "entrypoint: api process exited" >&2
fi
stop_all
exit 1
