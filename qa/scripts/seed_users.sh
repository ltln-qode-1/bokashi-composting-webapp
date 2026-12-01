#!/usr/bin/env bash
# Seed this run's synthetic users: make the signed-in QA user an admin, plus one
# plain target user tagged with the run. Prints {"target_id": "..."}.
source "$(dirname "$0")/_common.sh"
require_env
run_id="${1:?usage: seed_users.sh <run_id>}"
admin_email="${QA_LOGIN_EMAIL:?QA_LOGIN_EMAIL not set}"
target_email="qa+${run_id}-target@example.com"

sql "INSERT INTO users (google_sub, email, name) SELECT 'qa-admin-${run_id}', '${admin_email}', 'QA Admin ${run_id}' WHERE NOT EXISTS (SELECT 1 FROM users WHERE email = '${admin_email}')" >/dev/null
sql "UPDATE users SET is_admin = true WHERE email = '${admin_email}'" >/dev/null
sql "DELETE FROM users WHERE email = '${target_email}'" >/dev/null
id="$(sql "INSERT INTO users (google_sub, email, name) VALUES ('qa-target-${run_id}', '${target_email}', '${QA_TAG} target') RETURNING id")"
echo "{\"target_id\":\"${id}\"}"
