"use client";

import { useEffect } from "react";
import type { EventType, FeatureTarget } from "@bokashi/contracts/events";
import { track } from "@/lib/tracking";
import { useProgress, type ProgressItemId } from "./ProgressProvider";

/**
 * Ties one checklist to /api/me/progress. Returns how many rows are ticked
 * (saved value, or further if the animation got there) and a `tick` to mark
 * rows 1..n done. Reaching the end of the animation completes the item.
 */
export function useSavedChecklist(opts: {
  item: ProgressItemId;
  total: number;
  active: number;
  ended: boolean;
  completeEvent: EventType;
  target: FeatureTarget;
}): { done: number; tick: (n: number) => void } {
  const { item, total, active, ended, completeEvent, target } = opts;
  const { substepsDone, save } = useProgress();
  const saved = substepsDone(item);
  const reached = ended ? total : active;

  useEffect(() => {
    if (reached > saved) void save(item, reached, () => track(completeEvent, target));
  }, [reached, saved, item, save, completeEvent, target]);

  return {
    done: Math.max(saved, reached),
    tick: (n) => void save(item, Math.min(n, total), () => track(completeEvent, target)),
  };
}
