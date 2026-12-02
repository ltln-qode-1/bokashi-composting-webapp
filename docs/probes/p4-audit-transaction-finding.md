# Probe P4 finding: audit insert and content write share one transaction (BCW-153)

Recorded for readiness Q-data-model-audit-3 and Q-code-content-versioning-5.
The research evidence files were not available to this probe; the finding
comes from the repo code and the test below, not from the research contract.
It supersedes the Payload-based expectations in `p4-audit-payload-same-transaction/`,
which assumed a stack this repo does not use.

## Result: shared, in the Go API

`audit.WriteAudit(ctx, db, entry)` takes an `Execer`, and every content write
path passes it the same `pgx.Tx` as the change it records:

- `contentpublish.PgService.record` (publish, unpublish, restore): ledger row,
  audit row and bundle job in the caller's transaction.
- `tutorials` rollback: new version row and audit row, one `tx.Commit`.
- `contentjobs.PgJobStore.Finish`: schedule status update and audit row.

So a failure after the content write and after the audit insert rolls back
both, a failed content write leaves no audit row, and a failed audit insert
(the function returns the error, callers return before `Commit`) rolls back
the content write. No compensating step is needed for these paths.

## Test

`apps/api/internal/audit/transaction_integration_test.go`
(`TestAuditSharesContentTransaction`) runs four cases on a real pool and asserts
that content and audit rows are both absent or both present:

1. throw after content write and audit insert: both absent;
2. content write fails: no audit row;
3. audit insert rejected by the table's CHECK: content row absent;
4. no failure: both present.

It needs a migrated database and is skipped when `DATABASE_URL` is unset. It was
not run here (no database in this session).

## Caveat: denied and error outcomes

`audit.DeniedOnForbidden` writes a `denied` row on the pool, after the request,
outside any content transaction. That is intended (nothing was written, and a
rollback must not erase the denial), and a failure there is only reported to
`onErr`. Likewise a failed action that rolls back its transaction needs its
`error` audit row written in a second, committed transaction.
