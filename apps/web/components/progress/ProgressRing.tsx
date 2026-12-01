"use client";

import { getProgressCopy } from "@/content/progress";
import { useLocale } from "@/lib/i18n";
import { useProgress } from "./ProgressProvider";

const R = 20;
const C = 2 * Math.PI * R;

/** Ring of completed items out of all 8. Only the dash offset changes, no layout. */
export function ProgressRing({ className }: { className?: string }) {
  const { locale } = useLocale();
  const copy = getProgressCopy(locale);
  const { overview } = useProgress();
  if (!overview) return null;
  const total = 8;
  const done = overview.items.filter((i) => i.completed).length;

  return (
    <div className={className} role="img" aria-label={copy.ringLabel(done, total)}>
      <svg width="48" height="48" viewBox="0 0 48 48" aria-hidden="true">
        <circle cx="24" cy="24" r={R} fill="none" strokeWidth="5" className="stroke-bk-border" />
        <circle
          cx="24"
          cy="24"
          r={R}
          fill="none"
          strokeWidth="5"
          strokeLinecap="round"
          strokeDasharray={C}
          strokeDashoffset={C * (1 - done / total)}
          transform="rotate(-90 24 24)"
          className="stroke-bk-primary"
        />
        <text x="24" y="28" textAnchor="middle" className="fill-bk-ink text-[12px] font-bold">
          {done}/{total}
        </text>
      </svg>
    </div>
  );
}
