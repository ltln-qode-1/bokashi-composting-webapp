"use client";

import { useEffect, useState } from "react";
import { admin } from "@/content/admin";
import { Segmented } from "../Segmented";
import { ConfirmDialog } from "./ConfirmDialog";
import { patchErrorKey, SEARCH_DEBOUNCE_MS, useAdminUsers } from "./useAdminUsers";
import type { AdminUser, AdminUserPatch, UserStatusFilter } from "./useAdminUsers";

type ActionKey = "disable" | "enable" | "makeAdmin" | "removeAdmin";
interface Pending {
  user: AdminUser;
  action: ActionKey;
}

const u = admin.userMgmt;

const patchFor = (action: ActionKey): AdminUserPatch =>
  action === "disable"
    ? { status: "disabled" }
    : action === "enable"
      ? { status: "active" }
      : { isAdmin: action === "makeAdmin" };

const fmtDate = (iso: string | null) => (iso ? new Date(iso).toLocaleString("vi-VN") : u.never);

const rowBtn =
  "min-h-touch min-w-touch rounded-bk-sm border border-bk-border bg-bk-surface px-3 text-[13px] font-semibold text-bk-ink hover:bg-bk-ground focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-bk-primary";

/** /admin/users: search, status filter and per-row disable/admin actions behind confirm dialogs. */
export function UsersPage() {
  const [search, setSearch] = useState("");
  const [q, setQ] = useState("");
  const [status, setStatus] = useState<UserStatusFilter>("all");
  const [pending, setPending] = useState<Pending | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const { items, nextCursor, loading, failed, reload, loadMore, patch } = useAdminUsers(q, status);

  useEffect(() => {
    const t = setTimeout(() => setQ(search.trim()), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(t);
  }, [search]);

  const close = () => {
    setPending(null);
    setError(null);
  };

  const confirm = async () => {
    if (!pending) return;
    setBusy(true);
    setError(null);
    try {
      await patch(pending.user.id, patchFor(pending.action));
      setPending(null);
    } catch (e) {
      const key = patchErrorKey(e);
      setError(u.errors[key]);
      if (key === "notFound") reload();
    } finally {
      setBusy(false);
    }
  };

  const dialog = pending ? u.confirm[pending.action](pending.user.name) : null;

  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-col gap-1.5">
        <h1 className="m-0 text-[28px] font-bold leading-9">{u.heading}</h1>
        <p className="m-0 text-sm leading-5 text-bk-muted">{u.subheading}</p>
      </div>

      <div className="flex flex-wrap items-center gap-3">
        <input
          type="search"
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          aria-label={u.searchLabel}
          placeholder={u.searchPlaceholder}
          className="min-h-touch min-w-[240px] flex-1 rounded-bk-sm border border-bk-border bg-bk-surface px-3.5 text-sm text-bk-ink focus-visible:outline focus-visible:outline-2 focus-visible:outline-bk-primary"
        />
        <Segmented<UserStatusFilter> label={u.statusLabel} options={u.statuses} value={status} onChange={setStatus} />
      </div>

      {failed && (
        <div role="alert" className="flex flex-wrap items-center gap-3 rounded-bk-sm bg-bk-accent-tint px-4 py-3 text-[13px] text-bk-accent-dark">
          <span>{u.loadFailed}</span>
          <button type="button" onClick={reload} className={rowBtn}>
            {u.retry}
          </button>
        </div>
      )}

      <div className="overflow-x-auto rounded-bk-card bg-bk-surface">
        <table aria-label={u.tableLabel} className="w-full border-collapse text-left text-sm">
          <thead>
            <tr className="border-b border-bk-divider text-[13px] text-bk-muted">
              {Object.values(u.columns).map((c) => (
                <th key={c} scope="col" className="px-4 py-3 font-semibold">
                  {c}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {items.map((user) => (
              <tr key={user.id} data-testid={`user-row-${user.id}`} className="border-b border-bk-divider last:border-b-0">
                <td className="px-4 py-3">
                  <div className="font-semibold">{user.name}</div>
                  <div className="text-[13px] text-bk-muted">{user.email}</div>
                </td>
                <td className="px-4 py-3">{u.statusText[user.status]}</td>
                <td className="px-4 py-3">{user.isAdmin ? u.roleText.admin : u.roleText.user}</td>
                <td className="px-4 py-3">{fmtDate(user.lastLoginAt)}</td>
                <td className="px-4 py-3">{user.completedItems}</td>
                <td className="px-4 py-3">
                  <div className="flex flex-wrap gap-2">
                    {(["status", "admin"] as const).map((kind) => {
                      const action: ActionKey =
                        kind === "status" ? (user.status === "active" ? "disable" : "enable") : user.isAdmin ? "removeAdmin" : "makeAdmin";
                      const label = u[action];
                      return (
                        <button
                          key={kind}
                          type="button"
                          aria-label={u.rowAction(label, user.name)}
                          onClick={() => setPending({ user, action })}
                          className={rowBtn}
                        >
                          {label}
                        </button>
                      );
                    })}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {!loading && !failed && items.length === 0 && <p className="m-0 px-4 py-6 text-sm text-bk-muted">{u.empty}</p>}
        {loading && <p role="status" className="m-0 px-4 py-6 text-sm text-bk-muted">{u.loading}</p>}
      </div>

      {nextCursor && !loading && (
        <button type="button" onClick={loadMore} className={`${rowBtn} self-center`}>
          {u.loadMore}
        </button>
      )}

      {pending && dialog && (
        <ConfirmDialog
          title={dialog.title}
          body={dialog.body}
          okLabel={dialog.ok}
          busy={busy}
          error={error}
          onConfirm={confirm}
          onCancel={close}
        />
      )}
    </div>
  );
}
