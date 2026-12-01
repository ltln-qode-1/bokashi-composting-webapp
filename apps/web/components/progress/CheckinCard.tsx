"use client";

import { useState } from "react";
import { Card } from "@/components/ui";
import { getProgressCopy } from "@/content/progress";
import { useLocale } from "@/lib/i18n";
import { ProgressRing } from "./ProgressRing";
import { useProgress } from "./ProgressProvider";

/** Progress ring, streak and the daily check-in button. */
export function CheckinCard() {
  const { locale } = useLocale();
  const copy = getProgressCopy(locale);
  const { overview, checkin } = useProgress();
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  if (!overview) return null;
  const { streak } = overview;

  async function onCheckin() {
    setBusy(true);
    setFailed(!(await checkin()));
    setBusy(false);
  }

  return (
    <Card className="mx-4 mt-3 flex flex-col gap-3 lg:mx-0">
      <div className="flex items-center gap-3">
        <ProgressRing className="flex-none" />
        <div className="flex min-w-0 flex-1 flex-col">
          <span className="text-xs text-bk-muted">{copy.streakTitle}</span>
          <span className="text-[15px] font-bold">{copy.streakDays(streak.current)}</span>
          <span className="text-xs text-bk-muted">{copy.streakBest(streak.best)}</span>
        </div>
        <button
          type="button"
          onClick={onCheckin}
          disabled={streak.checkedInToday || busy}
          className="min-h-touch min-w-touch flex-none rounded-bk-sm bg-bk-primary px-4 text-sm font-semibold text-white focus-visible:outline focus-visible:outline-[3px] focus-visible:outline-offset-2 focus-visible:outline-bk-accent disabled:bg-bk-pill-neutral disabled:text-bk-illo-label"
        >
          {streak.checkedInToday ? copy.checkinDone : copy.checkinButton}
        </button>
      </div>
      {failed && (
        <p role="alert" className="m-0 text-xs text-bk-accent-dark">
          {copy.checkinFailed}
        </p>
      )}
    </Card>
  );
}
