#!/usr/bin/env bash
# Backend-effect check: print the signed-in QA user's stored decision for one consent
# purpose as JSON: {"decision": "...", "events": N}.
source "$(dirname "$0")/_common.sh"
require_env
purpose="${1:?usage: check_consent.sh <purpose>}"
email="${QA_LOGIN_EMAIL:?QA_LOGIN_EMAIL not set}"
uid="$(sql "SELECT id FROM users WHERE email = '${email}'")"
[ -n "$uid" ] || die "QA user ${email} not found"
row="$(sql "SELECT to_jsonb(c) FROM consent_current c WHERE user_id = '${uid}' AND purpose = '${purpose}'")"
[ -n "$row" ] || die "no consent_current row for ${purpose}"
events="$(sql "SELECT count(*) FROM consent_event WHERE user_id = '${uid}' AND purpose = '${purpose}'")"
echo "$row" | jq -c --argjson n "$events" '{decision: .decision, events: $n}'
