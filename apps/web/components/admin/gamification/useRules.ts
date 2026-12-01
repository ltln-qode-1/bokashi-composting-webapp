"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@bokashi/contracts/openapi";
import { api } from "@/lib/api";
import type { RuleBody, RuleDetail, RuleSummary } from "./types";

type RuleList = components["schemas"]["GamRuleList"];

const BASE = "/admin/gamification/rules";

export const rulesApi = {
  create: (body: RuleBody) => api<RuleDetail>(BASE, { method: "POST", json: { body } }),
  saveDraft: (id: string, body: RuleBody) => api<RuleDetail>(`${BASE}/${id}/draft`, { method: "PUT", json: { body } }),
  publish: (id: string) => api<RuleDetail>(`${BASE}/${id}/publish`, { method: "POST" }),
  rollback: (id: string, toVersion: number) => api<RuleDetail>(`${BASE}/${id}/rollback`, { method: "POST", json: { toVersion } }),
  retire: (id: string) => api<void>(`${BASE}/${id}`, { method: "DELETE" }),
};

/** Loads one async resource with a stale-response guard; `reload` refetches. */
function useLoad<T>(fetcher: () => Promise<T>) {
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

  return { data, setData, loading, failed, reload };
}

const fetchList = async (): Promise<RuleSummary[]> => (await api<RuleList>(BASE)).items;

export const useRuleList = () => useLoad(fetchList);

export function useRuleDetail(id: string | null) {
  const fetcher = useCallback(async (): Promise<RuleDetail | null> => (id ? api<RuleDetail>(`${BASE}/${id}`) : null), [id]);
  return useLoad(fetcher);
}
