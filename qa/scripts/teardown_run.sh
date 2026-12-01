#!/usr/bin/env bash
# Remove this run's synthetic target user (the QA login user is left alone).
source "$(dirname "$0")/_common.sh"
require_env
run_id="${1:?usage: teardown_run.sh <run_id>}"
sql "DELETE FROM users WHERE email = 'qa+${run_id}-target@example.com'" >/dev/null || true
