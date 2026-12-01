import type { components } from "@bokashi/contracts/openapi";

export type RuleSummary = components["schemas"]["GamRuleSummary"];
export type RuleDetail = components["schemas"]["GamRuleDetail"];
export type RuleVersion = components["schemas"]["GamRuleVersion"];
export type ValidationDetail = components["schemas"]["GamValidationDetail"];

export type RuleKind = RuleSummary["kind"];
export type CondType = "count" | "sequence" | "consecutive_days" | "all" | "any";
export type LeafType = Exclude<CondType, "all" | "any">;

export interface Filter {
  tags?: string[];
  categories?: string[];
  fieldPredicates?: { field: string; op: string; value: unknown }[];
}

/** DSL v1 condition (apps/api/internal/gamification/types.go). */
export interface Condition {
  type: CondType;
  metric?: "count" | "sum";
  field?: string;
  min?: number;
  withinSeconds?: number;
  steps?: { event: string; filter?: Filter }[];
  days?: number;
  grace?: { mode: string };
  children?: Condition[];
}

/** DSL v1 rule body. Fields the form does not edit (field predicates, grace) are carried through untouched. */
export interface RuleBody {
  id: string;
  version: number;
  dsl: "1";
  kind: RuleKind;
  event: string;
  filter?: Filter;
  condition: Condition;
  window?: { startsAt: string; endsAt: string };
  streak?: { graceHours: number; tzSource: "account" };
  reward: { type: "badge" | "points"; badgeId?: string; points?: number };
  repeatability: "once" | "once_per_window" | "unlimited";
}

/** Field path (as the API names it, "body.reward.points") -> messages. */
export type FieldErrors = Record<string, string[]>;
