# Probe P3: array row ids, step table name, step_id uniqueness (BCW-150)

Milestone M1. Part of the content-CMS probe set after P1 (BCW-142) and P2 (BCW-145).

## Status: written, NOT RUN

No package install or app boot was possible, and the research evidence files
were not present. Nothing here is an observed result. Run `probe.int.spec.ts`
in a scratch project with `payload@3.94.2`, the Postgres adapter and a
`tutorials` collection with `versions: { drafts: true }` and a `steps` array
field containing a text sub-field `stepId`.

## Questions

1. Does an array row keep its `id` across updates and across versions, or is it
   regenerated when the client omits it?
2. What are the Postgres table names for the array and its version copy?
3. Does Payload enforce uniqueness of a sub-field such as `stepId` within one
   document, across documents, or not at all?

## Expectations to confirm (from memory of Payload 3.x, UNVERIFIED)

- Row ids are generated on write when absent; sending the id back preserves it.
- Tables follow `<collection>_<field>` (e.g. `tutorials_steps`) and
  `_<collection>_v_version_<field>` (e.g. `_tutorials_v_version_steps`), with
  `_parent_id`, `_order` and a text `id` column.
- `unique: true` is not supported on array sub-fields, so there is no
  database constraint on `step_id`.

## What the implementation must do (provisional, pending the run)

- Treat `stepId` as the stable identity, not the row id. Reject duplicates in
  a field `validate` plus a `beforeValidate` hook. Add a Postgres unique index
  only if the run shows it can be created on the step table without Payload
  dropping it on schema push.
- Progress and checklist tables in this repo's Go API must key on `stepId`,
  never on `_order` or the row id.

## Observed result (fill in after the run)

- Row id after update with / without id sent: not run
- Row id in the version copy: not run
- Step table and version table names: not run
- Duplicate stepId within a document / across documents: not run
