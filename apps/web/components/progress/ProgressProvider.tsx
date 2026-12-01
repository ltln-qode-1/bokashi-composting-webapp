"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from "react";
import type { components } from "@bokashi/contracts/openapi";
import { EventType } from "@bokashi/contracts/events";
import { ApiError, api } from "@/lib/api";
import { LOGIN_PATH } from "@/components/auth/constants";
import { track } from "@/lib/tracking";

type Overview = components["schemas"]["ProgressOverview"];
type ItemProgress = components["schemas"]["ItemProgress"];
export type ProgressItemId = components["schemas"]["ProgressItemId"];
export type BadgeId = components["schemas"]["BadgeId"];

const SEEN_KEY = "bokashi:seen-badges";

interface ProgressContextValue {
  overview: Overview | null;
  /** Stored sub-steps done for one item (0 when unknown). */
  substepsDone: (item: ProgressItemId) => number;
  /** Raise the stored sub-steps done; lower values are ignored. */
  save: (item: ProgressItemId, substepsDone: number, completeTarget?: () => void) => Promise<void>;
  checkin: () => Promise<boolean>;
  /** Badge awaiting its celebration toast, if any. */
  toastBadge: BadgeId | null;
  dismissToast: () => void;
}

/** Outside a provider (isolated renders) progress is simply unavailable. */
const NO_PROGRESS: ProgressContextValue = {
  overview: null,
  substepsDone: () => 0,
  save: async () => {},
  checkin: async () => false,
  toastBadge: null,
  dismissToast: () => {},
};

const ProgressContext = createContext<ProgressContextValue>(NO_PROGRESS);

export function useProgress(): ProgressContextValue {
  return useContext(ProgressContext);
}

function readSeen(): string[] {
  try {
    const parsed: unknown = JSON.parse(window.localStorage.getItem(SEEN_KEY) ?? "[]");
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === "string") : [];
  } catch {
    return [];
  }
}

function writeSeen(seen: string[]): void {
  try {
    window.localStorage.setItem(SEEN_KEY, JSON.stringify(seen));
  } catch {
    // storage unavailable: the toast may show again next load
  }
}

/** Loads /api/me/progress once and shares it with the checklist, ring, check-in and toast. */
export function ProgressProvider({ children }: { children: React.ReactNode }) {
  const [overview, setOverview] = useState<Overview | null>(null);
  const [queue, setQueue] = useState<BadgeId[]>([]);
  const overviewRef = useRef<Overview | null>(null);
  const seenRef = useRef<string[] | null>(null);

  const handleError = useCallback((err: unknown) => {
    const body = err instanceof ApiError ? (err.body as { error?: string } | undefined) : undefined;
    if (err instanceof ApiError && err.status === 401 && body?.error === "account_disabled") {
      window.location.assign(`${LOGIN_PATH}?error=account_disabled`);
    }
  }, []);

  const apply = useCallback((next: Overview) => {
    overviewRef.current = next;
    setOverview(next);
    seenRef.current ??= readSeen();
    const fresh = next.badges.map((b) => b.badge).filter((b) => !seenRef.current?.includes(b));
    if (fresh.length === 0) return;
    seenRef.current = [...seenRef.current, ...fresh];
    writeSeen(seenRef.current);
    for (let i = 0; i < fresh.length; i++) track(EventType.BadgeEarned);
    setQueue((q) => [...q, ...fresh]);
  }, []);

  useEffect(() => {
    let cancelled = false;
    api<Overview>("/me/progress")
      .then((o) => {
        if (cancelled) return;
        // First load on a device: do not celebrate badges earned in earlier sessions.
        if (readSeen().length === 0 && o.badges.length > 0) writeSeen(o.badges.map((b) => b.badge));
        apply(o);
      })
      .catch(handleError);
    return () => {
      cancelled = true;
    };
  }, [apply, handleError]);

  const substepsDone = useCallback(
    (item: ProgressItemId) => overview?.items.find((i) => i.item === item)?.substepsDone ?? 0,
    [overview],
  );

  const save = useCallback<ProgressContextValue["save"]>(
    async (item, n, completeTarget) => {
      const current = overviewRef.current?.items.find((i) => i.item === item);
      if (n <= (current?.substepsDone ?? 0)) return;
      try {
        const stored = await api<ItemProgress>(`/me/progress/${item}`, { method: "PUT", json: { substepsDone: n } });
        if (stored.completed && !current?.completed) completeTarget?.();
        const base = overviewRef.current;
        if (base) {
          const items = base.items.some((i) => i.item === item)
            ? base.items.map((i) => (i.item === item ? stored : i))
            : [...base.items, stored];
          overviewRef.current = { ...base, items };
          setOverview(overviewRef.current);
        }
        const fresh = await api<Overview>("/me/progress");
        apply(fresh);
      } catch (err) {
        handleError(err);
      }
    },
    [apply, handleError],
  );

  const checkin = useCallback(async () => {
    try {
      const wasIn = overviewRef.current?.streak.checkedInToday ?? false;
      const next = await api<Overview>("/me/checkin", { method: "POST" });
      if (!wasIn && next.streak.checkedInToday) track(EventType.Checkin);
      apply(next);
      return true;
    } catch (err) {
      handleError(err);
      return false;
    }
  }, [apply, handleError]);

  const dismissToast = useCallback(() => setQueue((q) => q.slice(1)), []);

  const value = useMemo<ProgressContextValue>(
    () => ({ overview, substepsDone, save, checkin, toastBadge: queue[0] ?? null, dismissToast }),
    [overview, substepsDone, save, checkin, queue, dismissToast],
  );

  return <ProgressContext.Provider value={value}>{children}</ProgressContext.Provider>;
}
