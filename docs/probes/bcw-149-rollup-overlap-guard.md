# BCW-149: two-worker overlap guard for the rollup jobs (findings)

Status: static review only. The session had no Go toolchain and no database,
so the two-instance race was not executed. The probe below is the test to add
when a Postgres is available; the existing `*_integration_test.go` files in
`funnelrollup` and `segmentdaily` are the place to put it.

## How each in-process job guards against overlap

| Job | Lock call | Lock scope | Loser behaviour |
|---|---|---|---|
| funnelrollup | `pg_try_advisory_lock` | session, on one pooled conn, released in a deferred `pg_advisory_unlock` | returns `ran=false` |
| segmentdaily | `pg_try_advisory_xact_lock` | transaction | `Result.Skipped=true` |
| recproject, recommendations refresh, streakclose, partitions, audit, contentjobs | `pg_try_advisory_xact_lock` | transaction | returns without work |
| ruleworker sweep | `pg_try_advisory_xact_lock` | transaction | returns without work |
| ruleworker replay | `pg_try_advisory_lock` | session | returns without work |

Every job has its own distinct constant key, so two different jobs never block
each other. Non-blocking try-locks mean the second worker skips instead of
queueing, which is the intended "at most one run" behaviour.

## Findings

1. Transaction-scoped locks (most jobs) cannot leak: commit, rollback or a
   dropped connection releases them. Safe under crash and cancellation.
2. The two session-scoped jobs (funnelrollup, ruleworker replay) unlock with a
   `Background` context, which is correct for a cancelled run. If that unlock
   itself fails (network drop) the connection is still returned to the pool
   with the lock held, and every later run on any other connection then reports
   `ran=false` until that pooled connection is recycled. Mitigation: on unlock
   error, `conn.Hijack()` and close the connection instead of releasing it.
   Not changed here, since the ticket asks for a probe, not a fix.
3. funnelrollup writes `rollup_run` with `ON CONFLICT (job_name, run_day_utc)`
   only after taking the lock, so a skipped worker never overwrites the
   running row of the winner.
4. The `rolluphealth` monitor reads `rollup_run`; a skipped worker writes no
   row, so overlap never produces a false "failed" status.

## Probe to add (two workers, one database)

1. Start worker A on a job with a hook that blocks inside the locked section.
2. While A is blocked, call `RunOnce` on worker B (separate pool).
3. Assert B returns skipped (`ran=false` / `Skipped=true`) and wrote no
   `rollup_run` row.
4. Release A; assert exactly one `rollup_run` row with `status='ok'`.
5. Run A again after completion and assert it acquires the lock (no leak).
