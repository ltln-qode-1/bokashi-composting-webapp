"use client";

import { useState } from "react";
import { gamification } from "@/content/gamification";
import { ApiError } from "@/lib/api";
import { ConfirmDialog } from "../users/ConfirmDialog";
import { btnOutline, btnPrimary } from "./Field";
import { fieldName, groupDetails, validationDetails } from "./rule";
import { rulesApi } from "./useRules";
import type { RuleDetail } from "./types";

const p = gamification.publish;
const fmt = (iso: string | null) => (iso ? new Date(iso).toLocaleString("vi-VN") : p.neverPublished);

interface Props {
  rule: RuleDetail;
  /** The editor has changes that are not saved as the draft yet. */
  dirty: boolean;
  onChanged: (next: RuleDetail) => void;
}

/** S7: publish the draft, roll back to an older version, and read the version history. */
export function PublishPanel({ rule, dirty, onChanged }: Props) {
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<{ tone: "ok" | "error"; text: string } | null>(null);
  const [rollbackTo, setRollbackTo] = useState<number | null>(null);
  const [dialogError, setDialogError] = useState<string | null>(null);
  const hasDraft = rule.draftVersion > 0;

  const errorText = (err: unknown, fallback: string) => {
    const details = validationDetails(err);
    if (details?.length) {
      return Object.entries(groupDetails(details))
        .map(([path, msgs]) => `${fieldName(path)}: ${msgs.join(" ")}`)
        .join(" ");
    }
    if (err instanceof ApiError && err.status === 409) return p.noDraft;
    return fallback;
  };

  const publish = async () => {
    setBusy(true);
    setMessage(null);
    try {
      onChanged(await rulesApi.publish(rule.id));
      setMessage({ tone: "ok", text: p.published });
    } catch (err) {
      setMessage({ tone: "error", text: errorText(err, p.publishFailed) });
    } finally {
      setBusy(false);
    }
  };

  const rollback = async () => {
    if (rollbackTo === null) return;
    setBusy(true);
    setDialogError(null);
    try {
      onChanged(await rulesApi.rollback(rule.id, rollbackTo));
      setRollbackTo(null);
      setMessage({ tone: "ok", text: p.published });
    } catch (err) {
      setDialogError(errorText(err, p.rollbackFailed));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section aria-labelledby="publish-heading" data-testid={`publish-panel-${rule.id}`} className="flex flex-col gap-4 rounded-bk-card bg-bk-surface p-5">
      <h2 id="publish-heading" className="m-0 text-lg font-bold">
        {p.heading}
      </h2>
      <p data-testid={`awards-notice-${rule.id}`} className="m-0 rounded-bk-sm bg-bk-surface-tint px-3 py-2 text-[13px] leading-5 text-bk-primary-dark">
        {p.awardsNotice}
      </p>

      <div className="flex flex-wrap items-center gap-3">
        <button type="button" disabled={busy || !hasDraft || dirty} onClick={publish} className={btnPrimary}>
          {busy ? p.publishing : p.publish}
        </button>
        {!hasDraft && <span className="text-[13px] text-bk-muted">{p.noDraft}</span>}
        {hasDraft && dirty && <span className="text-[13px] text-bk-muted">{p.unsaved}</span>}
      </div>
      {message && (
        <p
          role={message.tone === "error" ? "alert" : "status"}
          className={`m-0 rounded-bk-sm px-3 py-2 text-[13px] ${message.tone === "error" ? "bg-bk-accent-tint text-bk-accent-dark" : "bg-bk-surface-tint text-bk-primary-dark"}`}
        >
          {message.text}
        </p>
      )}

      <div className="overflow-x-auto">
        <table aria-label={p.historyLabel} className="w-full border-collapse text-left text-sm">
          <thead>
            <tr className="border-b border-bk-divider text-[13px] text-bk-muted">
              {Object.values(p.columns).map((col) => (
                <th key={col} scope="col" className="px-3 py-2.5 font-semibold">
                  {col}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rule.versions.map((v) => (
              <tr key={v.id} data-testid={`version-row-${v.id}`} className="border-b border-bk-divider last:border-b-0">
                <td className="px-3 py-2.5 font-semibold">{gamification.list.version(v.version)}</td>
                <td className="px-3 py-2.5">{p.statuses[v.status]}</td>
                <td className="px-3 py-2.5">{fmt(v.publishedAt)}</td>
                <td className="px-3 py-2.5">
                  {v.status !== "draft" && (
                    <button
                      type="button"
                      aria-label={p.rollbackAria(v.version)}
                      disabled={busy}
                      onClick={() => {
                        setDialogError(null);
                        setRollbackTo(v.version);
                      }}
                      className={btnOutline}
                    >
                      {p.rollback}
                    </button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        {rule.versions.length === 0 && <p className="m-0 px-3 py-4 text-sm text-bk-muted">{p.historyEmpty}</p>}
      </div>

      {rollbackTo !== null && (
        <ConfirmDialog
          title={p.rollbackTitle(rollbackTo)}
          body={p.rollbackBody(rollbackTo)}
          okLabel={p.rollbackOk}
          busy={busy}
          error={dialogError}
          onConfirm={rollback}
          onCancel={() => setRollbackTo(null)}
        />
      )}
    </section>
  );
}

