#!/usr/bin/env bash
# Shared helpers for qa/scripts/*.sh — SOURCED by the step scripts, never run as
# a step itself (the leading underscore is just a convention; the QA runner only
# executes the script a suite names by basename).
#
# The QA runner hands every step script the run's namespace by ENV:
#   QA_RUN_ID    this run's unique id  — namespace EVERYTHING by it
#   QA_TAG       "QA RUN <run_id>"     — the human-visible marker on seeded rows
#   QA_BASE_URL  the app's base url
#   QA_EMAIL     the run's sign-in address (qa+<run_id>@… or a pool account)
#
# The run arrives already signed in (the repo's QA_LOGIN_CMD prints a Playwright
# storageState), so no script mints a session, and the app has no /test seam:
# seed the DB directly or call the app's own API.
#
# Secrets and connection strings (a DB url) come from THIS script's OWN
# environment — e.g. a qa/scripts/.env you keep out of git — NEVER from the suite
# JSON. Keep every script idempotent and namespaced: it must only ever touch this
# run's synthetic data, never a real user.
set -euo pipefail

# Print a message and fail the step. The last stderr line is surfaced verbatim
# in the QA verdict, so make it specific.
die() { echo "$*" >&2; exit 1; }

# Assert the runner-provided namespace env is present.
require_env() {
  : "${QA_RUN_ID:?QA_RUN_ID not set (run me via the QA runner, not by hand)}"
  : "${QA_BASE_URL:?QA_BASE_URL not set}"
}


# Run one SQL statement against this script's OWN database, unaligned and
# tuples-only, so a single-column SELECT prints just the value.
#   sql "SELECT …"
# ON_ERROR_STOP turns a failed statement into a non-zero exit → the step fails
# (SHELL_FAILED), which is exactly what we want for a broken precondition.
sql() {
  psql "${DATABASE_URL:?DATABASE_URL not set}" -v ON_ERROR_STOP=1 -qAt -c "$1"
}
