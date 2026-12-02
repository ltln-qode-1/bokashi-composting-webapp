"use client";

import Link from "next/link";
import { useEffect, useMemo, useRef, useState } from "react";
import { EventType } from "@bokashi/contracts/events";
import { getRecommendationsCopy } from "@/content/recommendations";
import { cn } from "@/lib/cn";
import { useLocale } from "@/lib/i18n";
import {
  fetchSlate,
  isHoldout,
  isServiceUnavailable,
  resolveItem,
  staticSlate,
  type RecommendationSlate as Slate,
  type SlateView,
} from "@/lib/recommendations";
import { trackRecommendation, type RecommendationProps } from "@/lib/tracking";

const FOCUS =
  "focus-visible:outline focus-visible:outline-[3px] focus-visible:outline-offset-2 focus-visible:outline-bk-accent";

/** Last slate the server returned; kept across remounts so a 503 does not blank the screen. */
let lastSlate: Slate | null = null;

/** Test hook: forget the kept slate. */
export function __resetSlateForTests(): void {
  lastSlate = null;
}

function propsOf(v: SlateView, slate: Slate): RecommendationProps {
  return {
    recId: v.recId,
    slotRank: v.item.slotRank,
    contentType: v.item.contentType,
    contentId: v.item.contentId,
    contentVersion: v.item.contentVersion,
    basis: slate.basis,
    arm: slate.arm,
  };
}

/**
 * Recommendation slate from GET /api/me/recommendations. Logs one
 * recommendation_shown per rendered item and recommendation_clicked on tap.
 * A holdout slate renders nothing. On a 503 the last slate stays; with none,
 * the static in-app list shows (never logged as a recommendation).
 */
export function RecommendationSlate() {
  const { locale } = useLocale();
  const c = getRecommendationsCopy(locale);
  const [slate, setSlate] = useState<Slate | null>(lastSlate);
  const [fallback, setFallback] = useState(false);
  const shown = useRef(new Set<string>());

  useEffect(() => {
    const ctrl = new AbortController();
    fetchSlate(ctrl.signal)
      .then((s) => {
        lastSlate = s;
        setSlate(s);
        setFallback(false);
      })
      .catch((err: unknown) => {
        if (ctrl.signal.aborted) return;
        if (isServiceUnavailable(err) && lastSlate === null) setFallback(true);
      });
    return () => ctrl.abort();
  }, []);

  const personalised = slate !== null && !isHoldout(slate);

  const views: SlateView[] = useMemo(() => {
    if (slate && personalised) {
      return [...slate.items]
        .sort((a, b) => a.slotRank - b.slotRank)
        .flatMap((it) => resolveItem(it, locale) ?? []);
    }
    return slate === null && fallback ? staticSlate(locale) : [];
  }, [slate, personalised, fallback, locale]);

  useEffect(() => {
    if (!slate || !personalised) return;
    for (const v of views) {
      if (shown.current.has(v.recId)) continue;
      shown.current.add(v.recId);
      trackRecommendation(EventType.RecommendationShown, propsOf(v, slate));
    }
  }, [slate, personalised, views]);

  if (views.length === 0) return null;

  return (
    <section aria-label={c.title} data-testid="recommendation-slate" className="px-4 pt-4 lg:px-8">
      <h2 className="m-0 text-lg font-bold leading-6 text-bk-ink">{c.title}</h2>
      <p className="m-0 text-sm leading-5 text-bk-muted">{slate === null ? c.fallbackNote : c.intro}</p>
      <ul className="m-0 mt-3 flex list-none flex-col gap-2 p-0">
        {views.map((v) => {
          const tag = v.item.contentType === "tutorial" ? c.tutorialTag : c.faqTag;
          return (
            <li key={v.recId}>
              <Link
                href={v.href}
                data-testid={`recommendation-${v.recId}`}
                aria-label={c.itemLabel(v.title, tag)}
                onClick={() => {
                  if (slate && personalised) {
                    trackRecommendation(EventType.RecommendationClicked, propsOf(v, slate));
                  }
                }}
                className={cn(
                  "flex min-h-[44px] flex-col justify-center gap-0.5 rounded-bk-lg bg-bk-surface px-4 py-3 text-bk-ink no-underline",
                  "transition-transform motion-safe:active:scale-[0.99]",
                  FOCUS,
                )}
              >
                <span className="text-xs leading-4 text-bk-muted">{tag}</span>
                <span className="text-base font-semibold leading-6">{v.title}</span>
              </Link>
            </li>
          );
        })}
      </ul>
    </section>
  );
}
