import { ApiError } from "@/lib/api";
import { gamification } from "@/content/gamification";
import type { Condition, FieldErrors, LeafType, RuleBody, RuleKind, ValidationDetail } from "./types";

/** Bounds mirror apps/api/internal/gamification/types.go. */
export const LIMITS = {
  maxCountUnwindowed: 1_000_000,
  maxBufferEntries: 10_000,
  maxWithinSeconds: 31_536_000,
  minSteps: 2,
  maxSteps: 5,
  maxDays: 366,
  maxChildren: 5,
  maxGraceHours: 12,
  maxPoints: 10_000,
} as const;

export const RULE_KEY = /^[a-z0-9][a-z0-9_-]{0,99}$/;

const e = gamification.editor.clientErrors;

export function newLeaf(type: LeafType): Condition {
  if (type === "sequence") return { type, steps: [{ event: "" }, { event: "" }] };
  if (type === "consecutive_days") return { type, days: 3 };
  return { type, metric: "count", min: 1 };
}

/** A blank rule body for the given kind; the key doubles as the default badge id. */
export function blankRule(kind: RuleKind): RuleBody {
  const base: RuleBody = {
    id: "",
    version: 1,
    dsl: "1",
    kind,
    event: "",
    condition: newLeaf("count"),
    reward: { type: "badge", badgeId: "" },
    repeatability: "once",
  };
  if (kind === "challenge") return { ...base, repeatability: "unlimited" };
  if (kind === "streak") {
    return { ...base, condition: newLeaf("consecutive_days"), streak: { graceHours: 0, tzSource: "account" } };
  }
  return base;
}

/** Fast client-side checks; same rules as the Go validator so the form blocks what the server would reject. */
export function validateRule(r: RuleBody, isNew: boolean): FieldErrors {
  const out: FieldErrors = {};
  const add = (path: string, msg: string) => (out[path] ??= []).push(msg);

  if (isNew && !RULE_KEY.test(r.id)) add("body.id", e.keyFormat);
  if (!r.event.trim()) add("body.event", e.eventRequired);

  if (r.reward.type === "badge" && !r.reward.badgeId?.trim()) add("body.reward.badgeId", e.badgeIdRequired);
  if (r.reward.type === "points" && !(Number.isInteger(r.reward.points) && r.reward.points! >= 1 && r.reward.points! <= LIMITS.maxPoints)) {
    add("body.reward.points", e.pointsRange(LIMITS.maxPoints));
  }

  if (r.kind === "challenge") {
    const w = r.window;
    if (w && (!w.startsAt || !w.endsAt)) add("body.window", e.windowBoth);
    else if (w && new Date(w.endsAt).getTime() <= new Date(w.startsAt).getTime()) add("body.window", e.windowOrder);
    if (r.repeatability === "once_per_window" && !w) add("body.window", e.windowRequired);
  }
  if (r.kind === "badge" && r.repeatability === "once_per_window") add("body.repeatability", e.badgeRepeat);

  if (r.kind === "streak" && r.streak) {
    const g = r.streak.graceHours;
    if (!Number.isInteger(g) || g < 0 || g > LIMITS.maxGraceHours) add("body.streak.graceHours", e.graceRange(LIMITS.maxGraceHours));
  }
  validateCondition(r.condition, "body.condition", add);
  return out;
}

function validateCondition(c: Condition, path: string, add: (p: string, m: string) => void): void {
  const within = c.withinSeconds ?? 0;
  const withinBad = !Number.isInteger(within) || within < 0 || within > LIMITS.maxWithinSeconds;
  if (c.type === "count") {
    if (c.metric === "sum" && !c.field?.trim()) add(`${path}.field`, e.sumField);
    if (withinBad) add(`${path}.withinSeconds`, e.withinRange(LIMITS.maxWithinSeconds));
    const limit = within > 0 ? LIMITS.maxBufferEntries : LIMITS.maxCountUnwindowed;
    if (!Number.isInteger(c.min) || c.min! < 1 || c.min! > limit) add(`${path}.min`, e.minRange(limit));
  } else if (c.type === "sequence") {
    const steps = c.steps ?? [];
    if (steps.length < LIMITS.minSteps || steps.length > LIMITS.maxSteps) add(`${path}.steps`, e.stepsRange(LIMITS.minSteps, LIMITS.maxSteps));
    if (steps.some((s) => !s.event.trim())) add(`${path}.steps`, e.stepEvent);
    if (withinBad) add(`${path}.withinSeconds`, e.withinRange(LIMITS.maxWithinSeconds));
  } else if (c.type === "consecutive_days") {
    if (!Number.isInteger(c.days) || c.days! < 1 || c.days! > LIMITS.maxDays) add(`${path}.days`, e.daysRange(LIMITS.maxDays));
  } else {
    const kids = c.children ?? [];
    if (kids.length < 1 || kids.length > LIMITS.maxChildren) add(`${path}.children`, e.childrenRange(LIMITS.maxChildren));
    kids.forEach((k, i) => validateCondition(k, `${path}.children[${i}]`, add));
  }
}

export const hasErrors = (f: FieldErrors) => Object.keys(f).length > 0;

/** Groups API validation details by path. */
export function groupDetails(details: ValidationDetail[]): FieldErrors {
  const out: FieldErrors = {};
  for (const d of details) (out[d.path] ??= []).push(d.message);
  return out;
}

/** Pulls 422 details out of an ApiError; null for any other failure. */
export function validationDetails(err: unknown): ValidationDetail[] | null {
  if (!(err instanceof ApiError) || err.status !== 422) return null;
  const details = (err.body as { details?: ValidationDetail[] } | undefined)?.details;
  return Array.isArray(details) ? details : [];
}

/** Display label for a field path; falls back to the nearest known parent. */
export function fieldName(path: string): string {
  const names: Readonly<Record<string, string | undefined>> = gamification.editor.fieldNames;
  let p: string = path.replace(/\[\d+\]/g, "");
  while (p) {
    const name = names[p];
    if (name) return name;
    const i = p.lastIndexOf(".");
    p = i < 0 ? "" : p.slice(0, i);
  }
  return names.body ?? "";
}

export const splitList = (s: string): string[] =>
  s
    .split(",")
    .map((x) => x.trim())
    .filter(Boolean);

/** ISO instant -> value of a datetime-local input (local time). */
export function toLocalInput(iso: string | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** datetime-local value -> ISO instant; "" when empty or unparseable. */
export function fromLocalInput(v: string): string {
  const d = new Date(v);
  return v && !Number.isNaN(d.getTime()) ? d.toISOString() : "";
}
