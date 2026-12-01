"use client";

import { useId, useState } from "react";
import { analytics } from "@/content/analytics";
import { btnOutline, inputCls } from "@/components/admin/gamification/Field";
import { FreshnessNotice } from "./FreshnessNotice";
import { useDropOff } from "./useAnalytics";
import type { DropOffData } from "./useAnalytics";

const c = analytics.dropOff;
const DAY_MS = 24 * 60 * 60 * 1000;
const WINDOW_DAYS = 14;
const MAX_DAYS = 366;

const isoDay = (d: Date): string => d.toISOString().slice(0, 10);
const dayNumber = (iso: string): number => Date.parse(`${iso}T00:00:00Z`) / DAY_MS;

function defaultRange(): { from: string; to: string } {
  const now = Date.now();
  return { from: isoDay(new Date(now - (WINDOW_DAYS - 1) * DAY_MS)), to: isoDay(new Date(now)) };
}

function StepBars({ data }: { data: DropOffData }) {
  const steps = data.funnel.steps;
  const first = steps[0];
  const base = first ? first.entered : 0;
  const rows = new Map(data.dropOff.rows.map((r) => [r.toStep, r]));

  return (
    <ol aria-label={c.stepsLabel} className="m-0 flex list-none flex-col gap-3 p-0">
      {steps.map((s) => {
        const overall = base > 0 ? s.entered / base : null;
        const row = rows.get(s.stepIndex);
        const relative = row ? row.conversionRate : null;
        const overallText = overall === null ? c.noPercent : c.percent(overall);
        const width = overall === null ? 0 : Math.min(100, Math.max(0, overall * 100));
        return (
          <li
            key={s.stepIndex}
            data-testid={`dropoff-step-${data.funnel.tutorialId}-${s.stepIndex}`}
            className="flex flex-col gap-2 rounded-bk-card bg-bk-surface p-4"
          >
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <span className="text-sm font-semibold">{c.step(s.stepIndex + 1)}</span>
              <span className="text-sm">{c.count(s.entered)}</span>
            </div>
            <div
              role="img"
              aria-label={c.barAria(s.stepIndex + 1, s.entered, overallText)}
              className="h-3 w-full overflow-hidden rounded-full bg-bk-pill-neutral"
            >
              <div className="h-full rounded-full bg-bk-primary" style={{ width: `${width}%` }} />
            </div>
            <dl className="m-0 flex flex-wrap gap-x-6 gap-y-1 text-[13px] text-bk-muted">
              <div className="flex gap-1.5">
                <dt>{c.columns.overall}:</dt>
                <dd className="m-0 font-semibold text-bk-ink">{overallText}</dd>
              </div>
              <div className="flex gap-1.5">
                <dt>{c.columns.relative}:</dt>
                <dd className="m-0 font-semibold text-bk-ink">{relative === null ? c.noPercent : c.percent(relative)}</dd>
              </div>
              {row && <div className="text-bk-accent-dark">{c.dropped(row.dropOffUsers)}</div>}
            </dl>
          </li>
        );
      })}
    </ol>
  );
}

/** /admin/analytics/drop-off: per-step funnel and drop-off of one tutorial (S1). Read-only. */
export function DropOffPage() {
  const initial = defaultRange();
  const [tutorial, setTutorial] = useState("");
  const [from, setFrom] = useState(initial.from);
  const [to, setTo] = useState(initial.to);
  const listId = useId();

  const span = dayNumber(to) - dayNumber(from) + 1;
  const rangeOk = Number.isFinite(span) && span >= 1 && span <= MAX_DAYS;
  const tutorialId = tutorial.trim();
  const { data, loading, failed, reload } = useDropOff(tutorialId, from, to, rangeOk);

  const noData = data !== null && data.funnel.steps.length === 0;

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-col gap-1.5">
        <h1 className="m-0 text-[28px] font-bold leading-9">{c.heading}</h1>
        <p className="m-0 text-sm leading-5 text-bk-muted">{c.subheading}</p>
      </div>

      <FreshnessNotice jobName="funnel-rollup" />

      <form
        aria-label={c.filtersLabel}
        onSubmit={(e) => e.preventDefault()}
        className="flex flex-wrap items-end gap-4 rounded-bk-card bg-bk-surface p-4"
      >
        <div className="flex min-w-[220px] flex-1 flex-col gap-1.5">
          <label htmlFor={`${listId}-tutorial`} className="text-[13px] font-semibold">
            {c.tutorialLabel}
          </label>
          <input
            id={`${listId}-tutorial`}
            list={listId}
            value={tutorial}
            onChange={(e) => setTutorial(e.target.value)}
            aria-describedby={`${listId}-help`}
            data-testid="dropoff-tutorial"
            className={inputCls}
          />
          <datalist id={listId}>
            {c.tutorialSuggestions.map((t) => (
              <option key={t} value={t} />
            ))}
          </datalist>
          <p id={`${listId}-help`} className="m-0 text-[13px] leading-5 text-bk-muted">
            {c.tutorialHelp}
          </p>
        </div>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={`${listId}-from`} className="text-[13px] font-semibold">
            {c.fromLabel}
          </label>
          <input id={`${listId}-from`} type="date" value={from} onChange={(e) => setFrom(e.target.value)} data-testid="dropoff-from" className={inputCls} />
        </div>
        <div className="flex flex-col gap-1.5">
          <label htmlFor={`${listId}-to`} className="text-[13px] font-semibold">
            {c.toLabel}
          </label>
          <input id={`${listId}-to`} type="date" value={to} onChange={(e) => setTo(e.target.value)} data-testid="dropoff-to" className={inputCls} />
        </div>
      </form>

      {rangeOk ? (
        <p data-testid="dropoff-window" className="m-0 text-[13px] font-semibold text-bk-muted">
          {c.windowLabel(span, from, to)}
        </p>
      ) : (
        <p role="alert" className="m-0 rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          {c.invalidRange}
        </p>
      )}

      {failed !== null && rangeOk && (
        <div role="alert" className="flex flex-wrap items-center gap-3 rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          <span>{c.loadFailed}</span>
          <button type="button" onClick={() => void reload()} className={btnOutline}>
            {c.retry}
          </button>
        </div>
      )}

      {rangeOk && tutorialId === "" && <p className="m-0 rounded-bk-card bg-bk-surface px-4 py-6 text-sm text-bk-muted">{c.needTutorial}</p>}
      {rangeOk && tutorialId !== "" && loading && (
        <p role="status" className="m-0 text-sm text-bk-muted">
          {c.loading}
        </p>
      )}
      {rangeOk && tutorialId !== "" && !loading && failed === null && noData && (
        <p data-testid="dropoff-empty" className="m-0 rounded-bk-card bg-bk-surface px-4 py-6 text-sm text-bk-muted">
          {c.empty}
        </p>
      )}
      {rangeOk && tutorialId !== "" && !loading && failed === null && data !== null && !noData && <StepBars data={data} />}
    </div>
  );
}
