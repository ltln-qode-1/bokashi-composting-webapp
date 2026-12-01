"use client";

import { useEffect, useId, useRef } from "react";
import { admin } from "@/content/admin";

export interface ConfirmDialogProps {
  title: string;
  body: string;
  okLabel: string;
  busy: boolean;
  error: string | null;
  onConfirm: () => void;
  onCancel: () => void;
}

const btn =
  "min-h-touch min-w-touch rounded-bk-sm px-4 text-sm font-semibold focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-bk-primary disabled:opacity-60";

/** Modal confirm with the failure shown inside, so a 409 stays next to the action that caused it. */
export function ConfirmDialog({ title, body, okLabel, busy, error, onConfirm, onCancel }: ConfirmDialogProps) {
  const titleId = useId();
  const cancelRef = useRef<HTMLButtonElement>(null);

  useEffect(() => {
    cancelRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !busy) onCancel();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [busy, onCancel]);

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-bk-ink/40 p-4"
      onClick={(e) => {
        if (e.target === e.currentTarget && !busy) onCancel();
      }}
    >
      <div role="alertdialog" aria-modal="true" aria-labelledby={titleId} className="w-full max-w-md rounded-bk-card bg-bk-surface p-5">
        <h2 id={titleId} className="m-0 text-lg font-bold">
          {title}
        </h2>
        <p className="mb-0 mt-2 text-sm leading-5 text-bk-muted">{body}</p>
        {error && (
          <p role="alert" className="mb-0 mt-3 rounded-bk-sm bg-bk-accent-tint px-3 py-2 text-[13px] text-bk-accent-dark">
            {error}
          </p>
        )}
        <div className="mt-5 flex flex-wrap justify-end gap-2">
          <button ref={cancelRef} type="button" disabled={busy} onClick={onCancel} className={`${btn} border border-bk-border bg-bk-surface text-bk-ink`}>
            {admin.userMgmt.confirm.cancel}
          </button>
          <button type="button" disabled={busy} onClick={onConfirm} className={`${btn} bg-bk-primary text-white`}>
            {okLabel}
          </button>
        </div>
      </div>
    </div>
  );
}
