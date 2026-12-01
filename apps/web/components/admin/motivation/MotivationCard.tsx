import { adminInsights } from "@/content/adminInsights";
import { formatNumber } from "../query";
import type { Overview } from "../types";

const m = adminInsights.motivation;

/** Check-ins, streaks, badges and the completion funnel. Renders nothing when the API omits it. */
export function MotivationCard({ data }: { data: Overview }) {
  const motivation = data.motivation;
  if (!motivation) return null;
  const { checkinUsers, avgStreak, badgesEarned, completionFunnel } = motivation;
  const empty = checkinUsers === 0 && badgesEarned === 0 && completionFunnel.every((s) => s.users === 0);
  const max = Math.max(1, ...completionFunnel.map((s) => s.users));

  const stats = [
    { key: "checkinUsers", label: m.checkinUsers, value: formatNumber(checkinUsers) },
    { key: "avgStreak", label: m.avgStreak, value: m.streakDays(avgStreak.toFixed(1)) },
    { key: "badgesEarned", label: m.badgesEarned, value: formatNumber(badgesEarned) },
  ];

  return (
    <section aria-labelledby="admin-motivation" className="flex min-w-0 flex-[2_1_440px] flex-col gap-4 rounded-bk-card bg-bk-surface p-5">
      <div className="flex flex-col gap-1">
        <h2 id="admin-motivation" className="m-0 text-lg font-bold">
          {m.title}
        </h2>
        <p className="m-0 text-[13px] text-bk-muted">{m.sub}</p>
      </div>
      {empty ? (
        <p className="m-0 text-[13px] text-bk-muted">{m.empty}</p>
      ) : (
        <>
          <ul className="m-0 grid list-none grid-cols-[repeat(auto-fit,minmax(120px,1fr))] gap-3 p-0">
            {stats.map((s) => (
              <li key={s.key} data-testid={`motivation-${s.key}`} className="flex flex-col gap-1 rounded-bk-sm bg-bk-surface-tint p-3">
                <span className="text-[13px] font-semibold">{s.label}</span>
                <span className="text-2xl font-bold">{s.value}</span>
              </li>
            ))}
          </ul>
          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-semibold">{m.funnelTitle}</span>
            {completionFunnel.length ? (
              <ul className="m-0 flex list-none flex-col gap-2 p-0">
                {completionFunnel.map((s) => (
                  <li key={`${s.eventType}-${s.target}`} data-testid={`completion-${s.target}`} className="flex flex-col gap-1">
                    <div className="flex items-baseline justify-between gap-2 text-[13px]">
                      <span>{m.stepNames[s.target] ?? s.target}</span>
                      <span className="text-bk-muted">{m.users(formatNumber(s.users))}</span>
                    </div>
                    <div className="h-2 overflow-hidden rounded-full bg-bk-admin-hour-low">
                      <div className="h-full rounded-full bg-bk-primary" style={{ width: `${(s.users / max) * 100}%` }} />
                    </div>
                  </li>
                ))}
              </ul>
            ) : (
              <p className="m-0 text-[13px] text-bk-muted">{m.funnelEmpty}</p>
            )}
          </div>
        </>
      )}
    </section>
  );
}
