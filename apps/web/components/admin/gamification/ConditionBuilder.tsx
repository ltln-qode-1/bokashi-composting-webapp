"use client";

import { gamification } from "@/content/gamification";
import { Field, btnOutline, inputCls } from "./Field";
import { LIMITS, newLeaf } from "./rule";
import type { CondType, Condition, FieldErrors, LeafType } from "./types";

const c = gamification.condition;
const num = (v: string) => (v === "" ? NaN : Number(v));
const numValue = (n: number | undefined) => (n === undefined || Number.isNaN(n) ? "" : n);

const LEAF_TYPES: LeafType[] = ["count", "sequence", "consecutive_days"];
const ALL_TYPES: CondType[] = [...LEAF_TYPES, "all", "any"];

interface Props {
  value: Condition;
  onChange: (next: Condition) => void;
  errors: FieldErrors;
  /** JSON path of this condition, e.g. "body.condition" or "body.condition.children[1]". */
  path: string;
  /** Streak rules are fixed to consecutive_days. */
  lockedType?: LeafType;
  nested?: boolean;
}

/** S5: edits one condition. A leaf is count, sequence or consecutive_days; all/any hold up to five leaves. */
export function ConditionBuilder({ value, onChange, errors, path, lockedType, nested = false }: Props) {
  const types: CondType[] = lockedType ? [lockedType] : nested ? LEAF_TYPES : ALL_TYPES;
  const errs = (p: string) => errors[`${path}.${p}`] ?? [];
  const patch = (p: Partial<Condition>) => onChange({ ...value, ...p });

  const setType = (t: CondType) => {
    if (t === value.type) return;
    if (t === "all" || t === "any") onChange({ type: t, children: value.children?.length ? value.children : [newLeaf("count")] });
    else onChange(newLeaf(t));
  };

  return (
    <div className="flex flex-col gap-4">
      <Field label={c.typeLabel} errors={errors[`${path}.type`]}>
        {(ctl) => (
          <select
            {...ctl}
            value={value.type}
            disabled={types.length === 1}
            onChange={(ev) => setType(ev.target.value as CondType)}
            className={inputCls}
          >
            {types.map((t) => (
              <option key={t} value={t}>
                {c.types[t]}
              </option>
            ))}
          </select>
        )}
      </Field>

      {value.type === "count" && (
        <div className="grid gap-4 md:grid-cols-2">
          <Field label={c.metricLabel}>
            {(ctl) => (
              <select {...ctl} value={value.metric ?? "count"} onChange={(ev) => patch({ metric: ev.target.value as "count" | "sum" })} className={inputCls}>
                {c.metrics.map((m) => (
                  <option key={m.value} value={m.value}>
                    {m.label}
                  </option>
                ))}
              </select>
            )}
          </Field>
          {value.metric === "sum" && (
            <Field label={c.fieldLabel} errors={errs("field")}>
              {(ctl) => <input {...ctl} type="text" value={value.field ?? ""} onChange={(ev) => patch({ field: ev.target.value })} className={inputCls} />}
            </Field>
          )}
          <Field label={c.minLabel} errors={errs("min")}>
            {(ctl) => <input {...ctl} type="number" min={1} value={numValue(value.min)} onChange={(ev) => patch({ min: num(ev.target.value) })} className={inputCls} />}
          </Field>
          <WithinField value={value} patch={patch} errors={errs("withinSeconds")} />
        </div>
      )}

      {value.type === "sequence" && (
        <div className="flex flex-col gap-3">
          <p className="m-0 text-[13px] font-semibold text-bk-ink">{c.stepsLabel}</p>
          {(value.steps ?? []).map((s, i) => (
            <div key={i} className="flex items-end gap-2">
              <div className="flex-1">
                <Field label={c.stepEvent(i + 1)}>
                  {(ctl) => (
                    <input
                      {...ctl}
                      type="text"
                      value={s.event}
                      onChange={(ev) => patch({ steps: value.steps!.map((x, j) => (j === i ? { ...x, event: ev.target.value } : x)) })}
                      className={inputCls}
                    />
                  )}
                </Field>
              </div>
              <button
                type="button"
                aria-label={c.removeStep(i + 1)}
                disabled={(value.steps?.length ?? 0) <= LIMITS.minSteps}
                onClick={() => patch({ steps: value.steps!.filter((_, j) => j !== i) })}
                className={`${btnOutline} px-0`}
              >
                <span aria-hidden="true">×</span>
              </button>
            </div>
          ))}
          {errs("steps").length > 0 && (
            <p role="alert" className="m-0 text-[13px] text-bk-accent-dark">
              {errs("steps").join(" ")}
            </p>
          )}
          <button
            type="button"
            disabled={(value.steps?.length ?? 0) >= LIMITS.maxSteps}
            onClick={() => patch({ steps: [...(value.steps ?? []), { event: "" }] })}
            className={`${btnOutline} self-start`}
          >
            {c.addStep}
          </button>
          <WithinField value={value} patch={patch} errors={errs("withinSeconds")} />
        </div>
      )}

      {value.type === "consecutive_days" && (
        <Field label={c.daysLabel} errors={errs("days")}>
          {(ctl) => (
            <input {...ctl} type="number" min={1} max={LIMITS.maxDays} value={numValue(value.days)} onChange={(ev) => patch({ days: num(ev.target.value) })} className={inputCls} />
          )}
        </Field>
      )}

      {(value.type === "all" || value.type === "any") && (
        <div className="flex flex-col gap-3">
          {(value.children ?? []).map((child, i) => (
            <fieldset key={i} className="m-0 flex flex-col gap-3 rounded-bk-sm border border-bk-border p-3">
              <legend className="px-1 text-[13px] font-semibold text-bk-muted">{c.childHeading(i + 1)}</legend>
              <ConditionBuilder
                nested
                value={child}
                path={`${path}.children[${i}]`}
                errors={errors}
                onChange={(next) => patch({ children: value.children!.map((x, j) => (j === i ? next : x)) })}
              />
              <button
                type="button"
                aria-label={c.removeChild(i + 1)}
                disabled={(value.children?.length ?? 0) <= 1}
                onClick={() => patch({ children: value.children!.filter((_, j) => j !== i) })}
                className={`${btnOutline} self-start`}
              >
                {c.removeChild(i + 1)}
              </button>
            </fieldset>
          ))}
          {errs("children").length > 0 && (
            <p role="alert" className="m-0 text-[13px] text-bk-accent-dark">
              {errs("children").join(" ")}
            </p>
          )}
          <button
            type="button"
            disabled={(value.children?.length ?? 0) >= LIMITS.maxChildren}
            onClick={() => patch({ children: [...(value.children ?? []), newLeaf("count")] })}
            className={`${btnOutline} self-start`}
          >
            {c.addChild}
          </button>
        </div>
      )}
    </div>
  );
}

function WithinField({ value, patch, errors }: { value: Condition; patch: (p: Partial<Condition>) => void; errors: string[] }) {
  return (
    <Field label={c.withinLabel} help={c.withinHelp} errors={errors}>
      {(ctl) => (
        <input
          {...ctl}
          type="number"
          min={0}
          value={numValue(value.withinSeconds ?? 0)}
          onChange={(ev) => patch({ withinSeconds: num(ev.target.value) })}
          className={inputCls}
        />
      )}
    </Field>
  );
}
