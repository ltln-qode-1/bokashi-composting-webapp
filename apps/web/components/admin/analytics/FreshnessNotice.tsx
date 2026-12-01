"use client";

import { analytics } from "@/content/analytics";
import { useFreshness } from "./useAnalytics";

const f = analytics.freshness;
const STALE_AFTER_MS = 36 * 60 * 60 * 1000;

function formatWhen(iso: string): string {
  return new Date(iso).toLocaleString("vi-VN", { dateStyle: "short", timeStyle: "short" });
}

/** How fresh the numbers are, from the latest rollup run of `jobName`. Warns when it failed or is older than 36 hours. */
export function FreshnessNotice({ jobName }: { jobName: string }) {
  const { data, loading, failed } = useFreshness();
  if (loading) return null;

  let text: string;
  let warn = true;
  if (failed !== null || data === null) {
    text = f.unavailable;
  } else {
    const jobs = data.jobs.filter((j) => j.jobName === jobName);
    const latest = jobs[0];
    const lastOk = jobs.find((j) => j.status === "succeeded" && j.finishedAt !== null);
    if (latest === undefined) {
      text = f.neverRun;
    } else if (latest.status === "failed") {
      text = f.failed;
    } else if (latest.status === "running") {
      text = f.running;
    } else if (lastOk === undefined || lastOk.finishedAt === null) {
      text = f.neverRun;
    } else if (Date.now() - new Date(lastOk.finishedAt).getTime() > STALE_AFTER_MS) {
      text = f.stale(formatWhen(lastOk.finishedAt));
    } else {
      text = f.updatedAt(formatWhen(lastOk.finishedAt));
      warn = false;
    }
  }

  return (
    <p
      role={warn ? "alert" : "status"}
      aria-label={f.label}
      data-testid={`freshness-${jobName}`}
      className={`m-0 rounded-bk-sm px-4 py-3 text-[13px] ${warn ? "bg-bk-accent-tint text-bk-accent-dark" : "bg-bk-surface text-bk-muted"}`}
    >
      {text}
    </p>
  );
}
