"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@bokashi/contracts/openapi";
import { api } from "@/lib/api";

export type Funnel = components["schemas"]["AnalyticsFunnel"];
export type DropOff = components["schemas"]["AnalyticsDropOff"];
export type Segments = components["schemas"]["AnalyticsSegments"];
export type Freshness = components["schemas"]["AnalyticsFreshness"];

const BASE = "/admin/analytics";

/** Loads one async resource with a stale-response guard; `reload` refetches. */
export function useLoad<T>(fetcher: () => Promise<T | null>) {
  const [data, setData] = useState<T | null>(null);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState<unknown>(null);
  const seq = useRef(0);

  const reload = useCallback(async () => {
    const mine = ++seq.current;
    setLoading(true);
    setFailed(null);
    try {
      const res = await fetcher();
      if (mine === seq.current) setData(res);
    } catch (err) {
      if (mine === seq.current) setFailed(err ?? new Error("load failed"));
    } finally {
      if (mine === seq.current) setLoading(false);
    }
  }, [fetcher]);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { data, loading, failed, reload };
}

/** Latest rollup run per job (GET only). */
export function useFreshness() {
  const fetcher = useCallback(() => api<Freshness>(`${BASE}/freshness`), []);
  return useLoad(fetcher);
}

export interface DropOffData {
  funnel: Funnel;
  dropOff: DropOff;
}

/** Funnel and drop-off of one tutorial over from..to; null until a tutorial is chosen. */
export function useDropOff(tutorialId: string, from: string, to: string, enabled: boolean) {
  const fetcher = useCallback(async (): Promise<DropOffData | null> => {
    if (!enabled || tutorialId === "") return null;
    const q = new URLSearchParams({ from, to });
    const [funnel, dropOff] = await Promise.all([
      api<Funnel>(`${BASE}/funnels/${encodeURIComponent(tutorialId)}?${q.toString()}`),
      api<DropOff>(`${BASE}/dropoff?${new URLSearchParams({ tutorialId, from, to }).toString()}`),
    ]);
    return { funnel, dropOff };
  }, [tutorialId, from, to, enabled]);
  return useLoad(fetcher);
}

/** Segment head counts as of `day` (the latest computed day when empty). Counts only. */
export function useSegments(day: string) {
  const fetcher = useCallback(() => {
    const q = day === "" ? "" : `?${new URLSearchParams({ day }).toString()}`;
    return api<Segments>(`${BASE}/segments${q}`);
  }, [day]);
  return useLoad(fetcher);
}
