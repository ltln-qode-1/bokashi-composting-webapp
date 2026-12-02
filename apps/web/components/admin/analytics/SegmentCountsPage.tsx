"use client";

import { useId, useState } from "react";
import { analytics } from "@/content/analytics";
import { btnOutline, inputCls } from "@/components/admin/gamification/Field";
import { FreshnessNotice } from "./FreshnessNotice";
import { useSegments } from "./useAnalytics";

const c = analytics.segments;
const SEGMENT_ORDER = ["new", "activated", "engaged", "power", "at_risk", "dormant", "churned"];
const DAY_BASIS_ORDER = ["account_tz", "utc_fallback"];

interface Row {
  key: string;
  label: string;
  count: number;
}

/** The known keys first (zero when absent), then any other key the endpoint returned. */
function buildRows(counts: Record<string, number>, order: string[], names: Record<string, string>): Row[] {
  const extra = Object.keys(counts)
    .filter((k) => !order.includes(k))
    .sort((a, b) => a.localeCompare(b));
  return [...order, ...extra].map((key) => ({ key, label: names[key] ?? key, count: counts[key] ?? 0 }));
}

function CountBars({ rows, label, prefix }: { rows: Row[]; label: string; prefix: string }) {
  const total = rows.reduce((sum, r) => sum + r.count, 0);
  return (
    <ul aria-label={label} className="m-0 flex list-none flex-col gap-3 p-0">
      {rows.map((r) => {
        const share = total > 0 ? r.count / total : null;
        const shareText = share === null ? c.noPercent : c.percent(share);
        const width = share === null ? 0 : Math.min(100, Math.max(0, share * 100));
        return (
          <li key={r.key} data-testid={`${prefix}-${r.key}`} className="flex flex-col gap-2 rounded-bk-card bg-bk-surface p-4">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <span className="text-sm font-semibold">{r.label}</span>
              <span className="text-sm">
                {c.count(r.count)} · {shareText}
              </span>
            </div>
            <div role="img" aria-label={c.barAria(r.label, r.count, shareText)} className="h-3 w-full overflow-hidden rounded-full bg-bk-pill-neutral">
              <div className="h-full rounded-full bg-bk-primary" style={{ width: `${width}%` }} />
            </div>
          </li>
        );
      })}
    </ul>
  );
}

function formatWhen(iso: string): string {
  return new Date(iso).toLocaleString("vi-VN", { dateStyle: "short", timeStyle: "short" });
}

/** /admin/analytics/segments: segment head counts and day-basis split as of a day (S4). Counts only, read-only. */
export function SegmentCountsPage() {
  const [day, setDay] = useState("");
  const dayId = useId();
  const { data, loading, failed, reload } = useSegments(day);

  // The API echoes the asked-for day even when it has no rollup; a null rule version marks "nothing computed".
  const empty = data !== null && (data.day === "" || data.segmentRuleVersion === null);

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-col gap-1.5">
        <h1 className="m-0 text-[28px] font-bold leading-9">{c.heading}</h1>
        <p className="m-0 text-sm leading-5 text-bk-muted">{c.subheading}</p>
      </div>

      <FreshnessNotice jobName="segment-daily" />

      <form aria-label={c.filtersLabel} onSubmit={(e) => e.preventDefault()} className="flex flex-wrap items-end gap-4 rounded-bk-card bg-bk-surface p-4">
        <div className="flex flex-col gap-1.5">
          <label htmlFor={`${dayId}-day`} className="text-[13px] font-semibold">
            {c.dayLabel}
          </label>
          <input
            id={`${dayId}-day`}
            type="date"
            value={day}
            onChange={(e) => setDay(e.target.value)}
            aria-describedby={`${dayId}-help`}
            data-testid="segments-day"
            className={inputCls}
          />
          <p id={`${dayId}-help`} className="m-0 text-[13px] leading-5 text-bk-muted">
            {c.dayHelp}
          </p>
        </div>
      </form>

      {failed !== null && (
        <div role="alert" className="flex flex-wrap items-center gap-3 rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          <span>{c.loadFailed}</span>
          <button type="button" onClick={() => void reload()} className={btnOutline}>
            {c.retry}
          </button>
        </div>
      )}

      {loading && (
        <p role="status" className="m-0 text-sm text-bk-muted">
          {c.loading}
        </p>
      )}
      {!loading && failed === null && empty && (
        <p data-testid="segments-empty" className="m-0 rounded-bk-card bg-bk-surface px-4 py-6 text-sm text-bk-muted">
          {c.empty}
        </p>
      )}
      {!loading && failed === null && data !== null && !empty && (
        <>
          <p data-testid="segments-meta" className="m-0 text-[13px] font-semibold text-bk-muted">
            {[c.asOf(data.day), data.computedAt !== null ? c.computedAt(formatWhen(data.computedAt)) : null, data.segmentRuleVersion !== null ? c.ruleVersion(data.segmentRuleVersion) : null]
              .filter((t): t is string => t !== null)
              .join(" · ")}
          </p>
          <CountBars rows={buildRows(data.counts, SEGMENT_ORDER, c.segmentNames)} label={c.segmentsLabel} prefix="segment" />
          <h2 className="m-0 text-lg font-bold">{c.dayBasisLabel}</h2>
          <CountBars rows={buildRows(data.dayBasisCounts, DAY_BASIS_ORDER, c.dayBasisNames)} label={c.dayBasisLabel} prefix="daybasis" />
        </>
      )}
    </div>
  );
}
