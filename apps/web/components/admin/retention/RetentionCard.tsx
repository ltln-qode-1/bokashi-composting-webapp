import { adminInsights } from "@/content/adminInsights";
import type { Overview } from "../types";

const r = adminInsights.retention;

/** Day 1 / 7 / 30 return rate of the users first seen in the period. Renders nothing when the API omits it. */
export function RetentionCard({ data }: { data: Overview }) {
  const retention = data.retention;
  if (!retention) return null;
  const measured = [retention.d1, retention.d7, retention.d30].some((v) => v !== null);

  return (
    <section aria-labelledby="admin-retention" className="flex min-w-0 flex-[1_1_340px] flex-col gap-4 rounded-bk-card bg-bk-surface p-5">
      <div className="flex flex-col gap-1">
        <h2 id="admin-retention" className="m-0 text-lg font-bold">
          {r.title}
        </h2>
        <p className="m-0 text-[13px] text-bk-muted">{r.sub}</p>
      </div>
      {measured ? (
        <ul className="m-0 grid list-none grid-cols-3 gap-3 p-0">
          {r.items.map((item) => {
            const value = retention[item.key];
            return (
              <li key={item.key} data-testid={`retention-${item.key}`} className="flex flex-col gap-1 rounded-bk-sm bg-bk-surface-tint p-3">
                <span className="text-[13px] font-semibold">{item.label}</span>
                <span className="text-2xl font-bold">{value === null ? "–" : `${Math.round(value)}%`}</span>
                <span className="text-xs text-bk-muted">{value === null ? r.notMeasured : item.hint}</span>
              </li>
            );
          })}
        </ul>
      ) : (
        <p className="m-0 text-[13px] text-bk-muted">{r.empty}</p>
      )}
    </section>
  );
}
