#!/usr/bin/env bash
# Backend-effect check: print the target user's stored role and status as JSON.
source "$(dirname "$0")/_common.sh"
require_env
run_id="${1:?usage: check_user.sh <run_id>}"
row="$(sql "SELECT to_jsonb(u) FROM users u WHERE email = 'qa+${run_id}-target@example.com'")"
[ -n "$row" ] || die "target user for run ${run_id} not found"
echo "$row" | jq -c '{is_admin: (.is_admin == true), disabled: ((.disabled == true) or (.is_disabled == true) or (.disabled_at != null and has("disabled_at")) or (.status == "disabled"))}'
