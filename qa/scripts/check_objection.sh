#!/usr/bin/env bash
# Backend-effect check: print whether the signed-in QA user has a marketing objection
# row as JSON: {"objected": "yes"|"no"}.
source "$(dirname "$0")/_common.sh"
require_env
email="${QA_LOGIN_EMAIL:?QA_LOGIN_EMAIL not set}"
uid="$(sql "SELECT id FROM users WHERE email = '${email}'")"
[ -n "$uid" ] || die "QA user ${email} not found"
n="$(sql "SELECT count(*) FROM marketing_objection WHERE user_id = '${uid}'")"
if [ "$n" -gt 0 ]; then echo '{"objected":"yes"}'; else echo '{"objected":"no"}'; fi
