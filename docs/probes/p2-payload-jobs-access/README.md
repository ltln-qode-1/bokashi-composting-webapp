# Probe P2: Payload jobs access defaults and job-driven write (BCW-145)

Task T-content-03, requirements REQ-3 and REQ-8, milestone M1.

## Status: written, NOT RUN

This session could not install packages or boot an app, and the research
evidence files named by the ticket (`scheduled-publish-run-as-d21.md`,
`scheduled-publish.md`, `payload-scheduled-publish.json`) were not present, so
nothing here is an observed result. The repo has no Payload dependency
(stack: Next.js + Go API + Postgres, no Redis). Run `probe.int.spec.ts` in a
scratch project with `payload@3.94.2`, the Postgres adapter, a `pages`
collection with `versions: { drafts: true }` whose `access.update` rejects a
demoted publisher, and a `publishPage` task.

## Questions

1. Default `jobs.access.queue`, `run` and `cancel` values.
2. Does a job write bypass collection access by default (`overrideAccess`)?
3. Test SP-13: a job queued for a user whose update access excludes publish
   must not change the content status when it runs.

## Expectations to confirm (from memory of Payload 3.x, UNVERIFIED)

- `jobs.access.queue`, `run` and `cancel` default to "any authenticated user"
  (`!!req.user`); `run` also accepts the cron secret bearer token.
- Local API calls inside a task handler default to `overrideAccess: true`, so
  a handler that calls `payload.update(...)` ignores collection access.

## What the implementation must do (provisional, pending the run)

- Never rely on the default job access: set `queue`, `run` and `cancel`
  explicitly to role checks.
- Every write in a job handler passes `overrideAccess: false` and the `user`
  loaded at run time (not the one captured at schedule time), so a demoted
  publisher is rejected by update access. Treat the rejection as a permanent
  failure: leave status unchanged, write an audit entry (outcome denied), no
  retry.
- On this repo's stack the same rule is the shape of
  `apps/api/internal/contentjobs`: `PgJobStore.Role` re-reads the role at run
  time and the job is audited either way.

## Acceptance criteria

| Criterion | State |
|---|---|
| Default queue, run and cancel access recorded | Test logs them; unrun |
| SP-13: demoted publisher's job leaves status unchanged | Test written, unrun |
| Default override access recorded; explicit false confirmed | Test written, unrun |

## Observed result (fill in after the run)

- Default access.queue / run / cancel: not run
- Handler write without overrideAccess, demoted user: not run
- Handler write with overrideAccess: false, demoted user: not run
