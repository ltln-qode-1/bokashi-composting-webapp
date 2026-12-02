# Probe P3: step table, row ids and step_id uniqueness (BCW-150)

Milestone M1, research task T-content-04, REQ-6.

## Method

The research assumed Payload on Postgres. This repo has no Payload (Next.js
web + Go API + goose migrations, see AGENTS.md), so there is no generated
schema to inspect and nothing to boot. The probe reads the committed schema
instead (`apps/api/db/migrations/0021_tutorials.sql`) and the step logic in
`apps/api/internal/tutorials/stepids.go` and `tutorials.go`. Each finding is
pinned by `apps/api/internal/tutorials/probe_p3_test.go`, which CI runs.

The earlier `probe.int.spec.ts` in this folder targets Payload 3.94.2, which
the repo does not use. It was never run and cannot be; treat it as obsolete.

## Findings

| Assumption | Held? | Result |
|---|---|---|
| (a) Array row ids are stable across edits | Not applicable, outcome holds | There are no Payload array rows. Steps are objects inside `tutorial_versions.steps` (JSONB array, `NOT NULL DEFAULT '[]'`). The only id is `stepId`. `PrepareSteps` never rewrites an id that is present, so a reorder changes position only, and an omitted id is generated once as `stp_<16 alphanumerics>`. |
| (b) Step table is `tutorials_steps` | No | No steps table exists. Steps live in column `steps` of `tutorial_versions` (columns: tutorial_id, version_no, status, title, steps, tag_ids, author_id, publish_at, published_at, created_at, plus later additions). Versions are append-only, so each version carries its own copy of the steps. |
| (c) `step_id` is unique | Partly | No database constraint exists on it (no column, no index). The app enforces uniqueness inside one version (`Normalize`, `PrepareSteps` return `ErrInvalid` on a duplicate). The same `stepId` in two tutorials is accepted. |

## Decisions

- `stepId` stays a plain text field on each step object, assigned by the
  server and never derived from row id or position. Progress tables key on it
  (`learner_completions.step_id`, `pending_reminder.step_id`) with no foreign
  key, which is already how they are built.
- Because uniqueness is only per version, any consumer keyed on `stepId`
  must also carry `tutorial_id`.

## Readiness Q-data-model-content-1

Closed. Value: no `tutorials_steps` table; steps are JSONB on
`tutorial_versions.steps`; row ids do not exist beyond `stepId`, which is
stable across reorder; `stepId` is unique per version only, enforced in the
application and not by the database.
