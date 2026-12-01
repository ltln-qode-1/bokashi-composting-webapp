"use client";

import { useId } from "react";
import type { ReactNode } from "react";

export const inputCls =
  "min-h-touch w-full rounded-bk-sm border border-bk-input-border bg-bk-surface px-3.5 text-sm text-bk-ink focus-visible:outline focus-visible:outline-2 focus-visible:outline-bk-primary disabled:bg-bk-ground disabled:text-bk-muted";

export const btnCls =
  "min-h-touch min-w-touch rounded-bk-sm px-4 text-sm font-semibold focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-bk-primary disabled:opacity-60";
export const btnOutline = `${btnCls} border border-bk-border bg-bk-surface text-bk-ink hover:bg-bk-ground`;
export const btnPrimary = `${btnCls} bg-bk-primary text-white hover:bg-bk-primary-dark`;

export interface FieldControlProps {
  id: string;
  "aria-invalid": boolean;
  "aria-describedby": string | undefined;
}

export interface FieldProps {
  label: string;
  help?: string;
  /** Messages for this field, from the client check or the API. */
  errors?: string[];
  testId?: string;
  children: (control: FieldControlProps) => ReactNode;
}

/** Label, control, help line and error lines wired together with ids. */
export function Field({ label, help, errors, testId, children }: FieldProps) {
  const id = useId();
  const helpId = `${id}-help`;
  const errId = `${id}-err`;
  const messages = errors ?? [];
  const hasErr = messages.length > 0;
  const describedBy = [help ? helpId : "", hasErr ? errId : ""].filter(Boolean).join(" ") || undefined;
  return (
    <div className="flex flex-col gap-1.5">
      <label htmlFor={id} className="text-[13px] font-semibold text-bk-ink">
        {label}
      </label>
      {children({ id, "aria-invalid": hasErr, "aria-describedby": describedBy })}
      {help && (
        <p id={helpId} className="m-0 text-[13px] leading-5 text-bk-muted">
          {help}
        </p>
      )}
      {hasErr && (
        <ul id={errId} role="alert" data-testid={testId} className="m-0 list-none p-0 text-[13px] text-bk-accent-dark">
          {messages.map((m) => (
            <li key={m}>{m}</li>
          ))}
        </ul>
      )}
    </div>
  );
}
