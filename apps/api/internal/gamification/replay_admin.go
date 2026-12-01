package gamification

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Replay run statuses stored in gam_replay_runs.status.
const (
	ReplayQueued  = "queued"
	ReplayRunning = "running"
	ReplayDone    = "done"
	ReplayFailed  = "failed"
)

// ActionReplayEnqueue is the audit action of E8.
const ActionReplayEnqueue = "replay_enqueue"

// Replay error codes.
const (
	CodeDryRunNotInMVP    = "DRY_RUN_NOT_IN_MVP"
	CodeReplayNotFound    = "replay_not_found"
	CodeVersionNotRunable = "version_not_replayable"
)

// ReplayStats is gam_replay_runs.stats: the cursor and the counters. The
// worker rewrites it with every page, so it can be read while the run goes.
type ReplayStats struct {
	TotalEvents            int64      `json:"total_events"`
	EventsProcessed        int64      `json:"events_processed"`
	Pages                  int64      `json:"pages"`
	AwardsInserted         int64      `json:"awards_inserted"`
	AwardsSkippedDuplicate int64      `json:"awards_skipped_duplicate"`
	CursorOccurredAt       *time.Time `json:"cursor_occurred_at,omitempty"`
	CursorEventID          *uuid.UUID `json:"cursor_event_id,omitempty"`
	Error                  string     `json:"error,omitempty"`
}

// Progress is the numeric percent, 0 to 100 with two decimals. A done run is
// 100; a run with no events to read is 0 until it is done.
func (s ReplayStats) Progress(status string) float64 {
	if status == ReplayDone {
		return 100
	}
	if s.TotalEvents <= 0 {
		return 0
	}
	p := float64(s.EventsProcessed) * 100 / float64(s.TotalEvents)
	return math.Min(99.99, math.Round(p*100)/100)
}

// ReplayRequest is the body of E8. Dry is a pointer so an absent field is
// false; a true value is refused.
type ReplayRequest struct {
	From        time.Time `json:"from"`
	To          time.Time `json:"to"`
	RuleVersion int       `json:"ruleVersion,omitempty"`
	Dry         *bool     `json:"dry,omitempty"`
}

// ReplayRun is the E8 and E9 response.
type ReplayRun struct {
	ReplayRunID   uuid.UUID   `json:"replayRunId"`
	RuleID        uuid.UUID   `json:"ruleId"`
	RuleVersionID uuid.UUID   `json:"ruleVersionId"`
	From          time.Time   `json:"from"`
	To            time.Time   `json:"to"`
	Status        string      `json:"status"`
	Progress      float64     `json:"progress"`
	Stats         ReplayStats `json:"stats"`
	StartedAt     *time.Time  `json:"startedAt"`
	FinishedAt    *time.Time  `json:"finishedAt"`
	// Deduplicated is true when the (version, range) already had a run.
	Deduplicated bool `json:"deduplicated"`
}

func (h *RuleAdminHandler) enqueueReplay(w http.ResponseWriter, r *http.Request) {
	id, ok := h.ruleID(w, r)
	if !ok {
		return
	}
	actor := actorID(r)
	var in ReplayRequest
	if !decodeAdminBody(r, w, &in) || in.From.IsZero() || in.To.IsZero() || !in.From.Before(in.To) || in.RuleVersion < 0 {
		h.fail(w, r, actor, ActionReplayEnqueue, "enqueue gamification replay",
			&CodedError{Status: http.StatusBadRequest, Code: CodeInvalidRequest}, id.String())
		return
	}
	if in.Dry != nil && *in.Dry {
		h.fail(w, r, actor, ActionReplayEnqueue, "enqueue gamification replay",
			&CodedError{Status: http.StatusUnprocessableEntity, Code: CodeDryRunNotInMVP}, id.String())
		return
	}
	run, err := h.Store.EnqueueReplay(r.Context(), actor, id, in)
	if err != nil {
		h.fail(w, r, actor, ActionReplayEnqueue, "enqueue gamification replay", err, id.String())
		return
	}
	status := http.StatusAccepted
	if run.Deduplicated {
		status = http.StatusOK
	}
	writeAdminJSON(w, status, run)
}

func (h *RuleAdminHandler) getReplay(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "replayRunId"))
	if err != nil {
		writeAdminError(w, http.StatusNotFound, CodeReplayNotFound)
		return
	}
	run, err := h.Store.GetReplay(r.Context(), id)
	if err != nil {
		h.fail(w, r, "", "", "read gamification replay", err)
		return
	}
	writeAdminJSON(w, http.StatusOK, run)
}

const replayColumns = `p.id, v.rule_id, p.rule_version_id, p.from_ts, p.to_ts, p.status,
  coalesce(p.stats, '{}'::jsonb), p.started_at, p.finished_at`

func scanReplay(row interface{ Scan(...any) error }) (ReplayRun, error) {
	var run ReplayRun
	var raw []byte
	if err := row.Scan(&run.ReplayRunID, &run.RuleID, &run.RuleVersionID, &run.From, &run.To, &run.Status,
		&raw, &run.StartedAt, &run.FinishedAt); err != nil {
		return run, err
	}
	if err := json.Unmarshal(raw, &run.Stats); err != nil {
		return run, err
	}
	run.Progress = run.Stats.Progress(run.Status)
	return run, nil
}

const replayFrom = ` FROM gam_replay_runs p JOIN gam_rule_versions v ON v.id = p.rule_version_id `

// GetReplay implements RuleAdminStore.
func (s PgRuleAdminStore) GetReplay(ctx context.Context, id uuid.UUID) (ReplayRun, error) {
	run, err := scanReplay(s.DB.QueryRow(ctx, `SELECT `+replayColumns+replayFrom+`WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return run, &CodedError{Status: http.StatusNotFound, Code: CodeReplayNotFound}
	}
	return run, err
}

// EnqueueReplay implements RuleAdminStore. The version is pinned here: the
// requested one, or the published one when none is named. A draft is never
// replayed. A repeated (version, range) returns the existing run; a failed
// one is queued again and resumes from its cursor.
func (s PgRuleAdminStore) EnqueueReplay(ctx context.Context, actor string, ruleID uuid.UUID, in ReplayRequest) (ReplayRun, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return ReplayRun{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	l, err := lockRule(ctx, tx, ruleID)
	if err != nil {
		return ReplayRun{}, err
	}
	var versionID uuid.UUID
	if in.RuleVersion == 0 {
		if l.current == nil {
			return ReplayRun{}, &CodedError{Status: http.StatusConflict, Code: CodeVersionNotRunable}
		}
		versionID = *l.current
	} else {
		var status string
		err := tx.QueryRow(ctx, `SELECT id, status FROM gam_rule_versions WHERE rule_id = $1 AND version = $2`,
			ruleID, in.RuleVersion).Scan(&versionID, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ReplayRun{}, &CodedError{Status: http.StatusNotFound, Code: CodeVersionNotFound}
		}
		if err != nil {
			return ReplayRun{}, err
		}
		if status == StatusDraft {
			return ReplayRun{}, &CodedError{Status: http.StatusConflict, Code: CodeVersionNotRunable}
		}
	}
	from, to := in.From.UTC(), in.To.UTC()
	runID := uuid.New()
	var created bool
	err = tx.QueryRow(ctx, `INSERT INTO gam_replay_runs (id, rule_version_id, from_ts, to_ts, status, stats)
		VALUES ($1, $2, $3, $4, 'queued', '{}'::jsonb)
		ON CONFLICT (rule_version_id, from_ts, to_ts) DO NOTHING RETURNING true`,
		runID, versionID, from, to).Scan(&created)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ReplayRun{}, err
	}
	if !created {
		if err := tx.QueryRow(ctx, `UPDATE gam_replay_runs SET status = CASE WHEN status = 'failed' THEN 'queued' ELSE status END
			WHERE rule_version_id = $1 AND from_ts = $2 AND to_ts = $3 RETURNING id`,
			versionID, from, to).Scan(&runID); err != nil {
			return ReplayRun{}, err
		}
	}
	run, err := scanReplay(tx.QueryRow(ctx, `SELECT `+replayColumns+replayFrom+`WHERE p.id = $1`, runID))
	if err != nil {
		return ReplayRun{}, err
	}
	run.Deduplicated = !created
	if err := insertAdminAudit(ctx, tx, actor, ActionReplayEnqueue, ruleID.String(), OutcomeSuccess,
		map[string]any{"replayRunId": runID.String(), "deduplicated": run.Deduplicated}); err != nil {
		return ReplayRun{}, err
	}
	return run, tx.Commit(ctx)
}
