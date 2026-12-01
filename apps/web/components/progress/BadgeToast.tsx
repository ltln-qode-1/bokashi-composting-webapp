"use client";

import { getProgressCopy } from "@/content/progress";
import { useLocale } from "@/lib/i18n";
import { useProgress } from "./ProgressProvider";

/** Celebration toast for the next unseen badge. Fades in with opacity only. */
export function BadgeToast() {
  const { locale } = useLocale();
  const copy = getProgressCopy(locale);
  const { toastBadge, dismissToast } = useProgress();
  if (!toastBadge) return null;
  const badge = copy.badges[toastBadge];

  return (
    <div
      role="status"
      data-testid="badge-toast"
      className="fixed inset-x-4 bottom-[calc(92px+env(safe-area-inset-bottom))] z-50 mx-auto flex max-w-[420px] items-center gap-3 rounded-bk-card bg-bk-primary-dark p-3 text-white shadow-lg motion-safe:animate-fadeIn md:bottom-6"
    >
      <div className="flex min-w-0 flex-1 flex-col">
        <span className="text-sm font-bold">{copy.badgeEarned(badge.title)}</span>
        <span className="text-xs">{badge.text}</span>
      </div>
      <button
        type="button"
        onClick={dismissToast}
        aria-label={copy.toastClose}
        className="flex min-h-touch min-w-touch flex-none items-center justify-center rounded-full text-white focus-visible:outline focus-visible:outline-[3px] focus-visible:outline-offset-2 focus-visible:outline-bk-accent"
      >
        <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true">
          <path d="M6 6l12 12M18 6L6 18" />
        </svg>
      </button>
    </div>
  );
}
