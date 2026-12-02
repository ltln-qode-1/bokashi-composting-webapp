# Probe P4: audit insert and Payload write share one transaction (BCW-153)

Milestone M1. Part of the content-CMS probe set after P1 (BCW-142) and P2 (BCW-145).

## Status: written, NOT RUN

No package install or app boot was possible, and the research evidence files
were not present. Nothing here is an observed result. Run `probe.int.spec.ts`
in a scratch project with `payload@3.94.2`, the Postgres adapter, a `pages`
collection and an `audit-log` collection on the same adapter.

## Question

If an audit row is inserted in the same request as a Payload write and the
request then fails, are both rolled back (one transaction), or does the audit
row survive (separate connections)?

## Expectations to confirm (from memory of Payload 3.x, UNVERIFIED)

- A Payload local API call that is given `req` joins the transaction held in
  `req.transactionID`; a call without `req` opens its own transaction and
  commits independently.
- A raw insert through `payload.db.drizzle` joins the transaction only when it
  runs on the session for `req.transactionID`; otherwise it runs on the pool
  and commits immediately.

## What the implementation must do (provisional, pending the run)

- Open the transaction explicitly (`initTransaction(req)`,
  `commitTransaction(req)`, `killTransaction(req)`) and pass the same `req` to
  the content write and to the audit write.
- If the run shows the audit insert cannot join the Payload transaction, write
  the audit row from an `afterChange` hook that uses `req`, or do the content
  write and audit insert in the Go API, where
  `audit.WriteAudit(ctx, db, entry)` already takes an `Execer`, so one
  `pgx.Tx` can be passed to both statements.
- A denied or failed action still needs an audit row: write it in a separate,
  committed transaction after the rollback.

## Observed result (fill in after the run)

- Joined write then forced failure, content row / audit row present: not run
- Write without req, content row / audit row present: not run
- Raw drizzle insert on the pool vs on the request session: not run
