"use client";

import Link from "next/link";
import { gamification } from "@/content/gamification";
import { btnOutline, btnPrimary } from "./Field";
import { useRuleList } from "./useRules";

const g = gamification.list;

/** /admin/gamification: every live rule with its published and draft versions. */
export function RulesPage() {
  const { data, loading, failed, reload } = useRuleList();
  const items = data ?? [];

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <div className="flex flex-col gap-1.5">
          <h1 className="m-0 text-[28px] font-bold leading-9">{g.heading}</h1>
          <p className="m-0 text-sm leading-5 text-bk-muted">{g.subheading}</p>
        </div>
        <Link href="/admin/gamification/new" className={`${btnPrimary} inline-flex items-center`}>
          {g.create}
        </Link>
      </div>

      {failed !== null && (
        <div role="alert" className="flex flex-wrap items-center gap-3 rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          <span>{g.loadFailed}</span>
          <button type="button" onClick={() => void reload()} className={btnOutline}>
            {g.retry}
          </button>
        </div>
      )}

      <div className="overflow-x-auto rounded-bk-card bg-bk-surface">
        <table aria-label={g.tableLabel} className="w-full border-collapse text-left text-sm">
          <thead>
            <tr className="border-b border-bk-divider text-[13px] text-bk-muted">
              {Object.values(g.columns).map((c) => (
                <th key={c} scope="col" className="px-4 py-3 font-semibold">
                  {c}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {items.map((r) => (
              <tr key={r.id} data-testid={`rule-row-${r.id}`} className="border-b border-bk-divider last:border-b-0">
                <td className="px-4 py-3 font-semibold">{r.key}</td>
                <td className="px-4 py-3">{gamification.kinds[r.kind]}</td>
                <td className="px-4 py-3">{r.currentVersion > 0 ? gamification.list.version(r.currentVersion) : g.noVersion}</td>
                <td className="px-4 py-3">{r.draftVersion > 0 ? gamification.list.version(r.draftVersion) : g.noDraft}</td>
                <td className="px-4 py-3">
                  <Link href={`/admin/gamification/${r.id}`} aria-label={g.openAria(r.key)} className={`${btnOutline} inline-flex items-center`}>
                    {g.open}
                  </Link>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {loading && (
          <p role="status" className="m-0 px-4 py-6 text-sm text-bk-muted">
            {g.loading}
          </p>
        )}
        {!loading && failed === null && items.length === 0 && <p className="m-0 px-4 py-6 text-sm text-bk-muted">{g.empty}</p>}
      </div>
    </div>
  );
}
