# T-gamification-rules-01: gamification defaults

Ticket: BCW-191. Requirements: REQ-12, REQ-13, REQ-15, REQ-16, REQ-18. Milestone: M3 Rules and gamification.

Status: recorded by the delegated product owner (agent), awaiting human sign-off. The research bundle files
(`knowledge/streak-rules.md`, `gamification-rule-dsl.md`, `decisions.md`) were not readable in this session, so the
values below come from the repo's implemented behaviour and the conservative option wherever a choice was open.
Where research and code disagree, change the code first and then update this record.

DECISION: `graceHours` = 0 (label: placeholder).
- Reason: 0 is the conservative value and is what `apps/api/internal/gamification/validate.go` accepts by default (the default `StreakCfg` uses `GraceHours: 0`). Any grace changes what learners see and is not yet researched.
- Alternatives: 1 to 12 (the allowed range, `MaxGraceHours = 12`). Revisit after real check-in timing data exists.

DECISION: the streak day boundary uses the account timezone (IANA), with UTC fallback when it is empty or invalid (`tzSource: "account"`, D3).
- Reason: matches `Options.Timezone` in `apps/api/internal/gamification/types.go` and the same rule as T-platform-events-3, so events and streaks agree on what a day is.
- Alternatives: always UTC (simpler, but unfair to learners far from UTC); a fixed `Asia/Ho_Chi_Minh` (fits the Vietnamese audience, wrong for travellers).

DECISION: covered outage days do NOT add to streak length.
- Reason: the evaluator increments the run once per day with a qualifying event (`step.go`); a day inside an outage window neither extends nor breaks the streak. The streak counts days the learner actually acted.
- Alternatives: count covered days as completed (inflates streaks and rewards a day with no activity).

DECISION: a multi-day outage covers every missed day that overlaps a registered window, not only a single day. The cover is bounded by the window itself, and a window may span at most 31 days (`maxOutage` in `apps/api/internal/streakclose/outages.go`).
- Reason: this is what the shipped evaluator does (`gapCovered` checks each missed day). Narrowing to a single day would need a code change.
- Alternatives: "single day only" (more conservative; reopen if outage windows get abused).

DECISION: platform administrators (`users.is_admin`) enter outage windows, through `POST /api/admin/gamification/outages`. Each entry needs a `source` and writes a row to `gam_outage_audit`.
- Reason: this is the only entry path in the code (`auth.RequireAdmin`), and the audit trail makes it reviewable. The owning role is the product owner acting through an admin account.
- Alternatives: automatic detection from health checks (no human error, but false positives silently grant cover).

DECISION: awards are never re-judged when a rule is edited. An edit applies to events from then on; badges and points already awarded stay.
- Reason: learners must not lose or gain awards retroactively because of a content edit. Rules are versioned (`Rule.Version`).
- Alternatives: re-run the history on edit (costly and can revoke awards).

DECISION: freezes (REQ-17) are out of this release.
- Reason: `Grace.Mode` supports only `none`; `pre_equipped_token` is rejected with "freezes deferred" (see `gamification/validate.go` and its test).
- Alternatives: ship pre-equipped freeze tokens later, after `graceHours` data is in.
