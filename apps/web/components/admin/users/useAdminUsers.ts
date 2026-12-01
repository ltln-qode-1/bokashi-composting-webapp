"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import type { components } from "@bokashi/contracts/openapi";
import { api, ApiError } from "@/lib/api";

export type AdminUser = components["schemas"]["AdminUser"];
export type AdminUserList = components["schemas"]["AdminUserList"];
export type AdminUserPatch = components["schemas"]["AdminUserPatch"];
export type UserStatusFilter = "all" | "active" | "disabled";

export const SEARCH_DEBOUNCE_MS = 300;

export function usersPath(q: string, status: UserStatusFilter, cursor?: string | null): string {
  const p = new URLSearchParams();
  if (q) p.set("q", q);
  if (status !== "all") p.set("status", status);
  if (cursor) p.set("cursor", cursor);
  const qs = p.toString();
  return `/admin/users${qs ? `?${qs}` : ""}`;
}

/** Status-code -> copy key for a failed PATCH. */
export function patchErrorKey(e: unknown): "lastAdmin" | "self" | "notFound" | "forbidden" | "generic" {
  if (!(e instanceof ApiError)) return "generic";
  if (e.status === 404) return "notFound";
  if (e.status === 403) return "forbidden";
  if (e.status === 409) {
    const msg = (e.body as { error?: string } | undefined)?.error ?? "";
    return /self|yourself/i.test(msg) ? "self" : "lastAdmin";
  }
  return "generic";
}

/** Paged, filtered user list. Refetches from the first page whenever q or status change. */
export function useAdminUsers(q: string, status: UserStatusFilter) {
  const [items, setItems] = useState<AdminUser[]>([]);
  const [nextCursor, setNextCursor] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const seq = useRef(0);

  const load = useCallback(
    async (cursor?: string | null) => {
      const mine = ++seq.current;
      setLoading(true);
      setFailed(false);
      try {
        const res = await api<AdminUserList>(usersPath(q, status, cursor));
        if (mine !== seq.current) return;
        setItems((prev) => (cursor ? [...prev, ...res.items] : res.items));
        setNextCursor(res.nextCursor);
      } catch {
        if (mine === seq.current) setFailed(true);
      } finally {
        if (mine === seq.current) setLoading(false);
      }
    },
    [q, status],
  );

  useEffect(() => {
    void load();
  }, [load]);

  const patch = useCallback(async (id: string, body: AdminUserPatch) => {
    const updated = await api<AdminUser>(`/admin/users/${id}`, { method: "PATCH", json: body });
    setItems((prev) => prev.map((u) => (u.id === id ? { ...u, ...updated, completedItems: u.completedItems } : u)));
  }, []);

  return { items, nextCursor, loading, failed, reload: () => load(), loadMore: () => load(nextCursor), patch };
}
