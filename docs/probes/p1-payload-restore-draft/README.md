# Probe P1: restore and draft write on Payload 3.94.2 (BCW-142)

Task T-content-02, requirement REQ-4, milestone M1.

## Status: written, NOT RUN

This session could not install packages or boot an app, and the research
evidence files named by the ticket (`content-versioning.md`,
`content-admin.md`, `payload-restore-and-step-ids.json`) were not present at
the stated path, so nothing here is an observed result. The repo has no
Payload dependency (stack: Next.js + Go API + Postgres).

## Question

Does writing an old version's payload as a draft leave the published document
unchanged, and is a restore-version operation safe (research issue 18389)?

## Probe

`probe.int.spec.ts` publishes v1, drafts v2, then rolls back to v1 by two paths:

1. Copy path: `findVersionByID`, then `update({ draft: true })` with the old content.
2. Restore path: `restoreVersion`, with and without `draft: true`.

For each it reads the live document (no `draft` flag) and logs title and
status. Setup: a scratch project with `payload@3.94.2`, the Postgres adapter
and a `pages` collection with `versions: { drafts: true }`, run with that
project's integration test runner.

## Decision (provisional, pending the run)

Use the copy path. Reason: `update({ draft: true })` is the documented way to
write a draft without touching the published row, which is what the acceptance
criterion needs (live keeps reading v2 until publish). `restoreVersion` without
`draft` writes the version back as the document itself, which is the call issue
18389 questions; adopt it only if the run shows the live document unchanged. I
could not read the issue text here, so its exact claim is unverified.

## Acceptance criteria

| Criterion | State |
|---|---|
| Test publishes v1, drafts v2, rolls back via the chosen path, live reads v2 until publish | Test written, unrun. It asserts the draft read and the post-publish result, and logs the live title for the report. |
| Result states restore vs copy, with reason | Provisional answer above; confirm after the run. |
| Q-deliverable-1 closed with the observed result | OPEN. It cannot be closed without an observed result. |

## Observed result (fill in after the run)

- Copy path, live title after rollback draft: not run
- restoreVersion, live title / status: not run
- restoreVersion with draft: true, live title / status: not run
- Q-deliverable-1: open
