import type { components } from "@bokashi/contracts/openapi";
import { getFaqs } from "@/content/faqs";
import { getSetupStep } from "@/content/setupSteps";
import { SETUP_STEP_NUMBERS } from "@/content/types";
import type { Locale } from "@/lib/i18n";
import { ApiError, api } from "./api";

export type RecommendationSlate = components["schemas"]["RecommendationSlate"];
export type SlateItem = RecommendationSlate["items"][number];

export interface SlateView {
  recId: string;
  item: SlateItem;
  title: string;
  href: string;
}

/** The server's holdout arm: the learner sees no slate and no shown event is logged. */
export const HOLDOUT_ARM = "holdout";

export const isHoldout = (slate: RecommendationSlate): boolean => slate.arm === HOLDOUT_ARM;

/** Stable per content version, so one rendered item is one recId. */
export const recIdOf = (item: SlateItem): string =>
  `${item.contentType}:${item.contentId}:v${item.contentVersion}`;

export function fetchSlate(signal?: AbortSignal): Promise<RecommendationSlate> {
  return api<RecommendationSlate>("/me/recommendations", { signal });
}

export const isServiceUnavailable = (err: unknown): boolean => err instanceof ApiError && err.status === 503;

/** Resolves an item to its title and route; null when the content is not in the app. */
export function resolveItem(item: SlateItem, locale: Locale): SlateView | null {
  if (item.contentType === "tutorial") {
    const n = Number(item.contentId);
    if (!(SETUP_STEP_NUMBERS as readonly number[]).includes(n)) return null;
    const step = getSetupStep(n as (typeof SETUP_STEP_NUMBERS)[number], locale);
    return { recId: recIdOf(item), item, title: step.title, href: `/setup/${n}` };
  }
  const faq = getFaqs(locale).find((f) => f.slug === item.contentId);
  if (!faq) return null;
  return { recId: recIdOf(item), item, title: faq.listTitle, href: `/faq/${faq.slug}` };
}

/** The static in-app list: every setup step, then every FAQ. */
export function staticSlate(locale: Locale): SlateView[] {
  const items: SlateItem[] = [
    ...SETUP_STEP_NUMBERS.map((n) => ({ contentType: "tutorial" as const, contentId: String(n) })),
    ...getFaqs(locale).map((f) => ({ contentType: "faq" as const, contentId: f.slug })),
  ].map((x, i) => ({ ...x, contentVersion: 1, slotRank: i + 1, reasonCode: "static_fallback" }));
  return items.flatMap((it) => resolveItem(it, locale) ?? []);
}
