import type { Locale } from "@/lib/i18n";

export interface RecommendationsCopy {
  /** aria-label and heading of the slate. */
  title: string;
  intro: string;
  tutorialTag: string;
  faqTag: string;
  /** Accessible name of one card link. */
  itemLabel: (title: string, tag: string) => string;
  /** Shown above the static list when the slate could not be loaded. */
  fallbackNote: string;
}

export const recommendationsCopyByLocale: Record<Locale, RecommendationsCopy> = {
  vi: {
    title: "Gợi ý cho bạn",
    intro: "Những nội dung nên xem tiếp theo.",
    tutorialTag: "Thiết lập thùng",
    faqTag: "Cẩm nang sự cố",
    itemLabel: (title, tag) => `${tag}: ${title}`,
    fallbackNote: "Chưa tải được gợi ý riêng, đây là danh sách có sẵn.",
  },
  en: {
    title: "Suggested for you",
    intro: "What to look at next.",
    tutorialTag: "Bin setup",
    faqTag: "Troubleshooting",
    itemLabel: (title, tag) => `${tag}: ${title}`,
    fallbackNote: "Personal suggestions could not be loaded; here is the default list.",
  },
};

export function getRecommendationsCopy(locale: Locale = "vi"): RecommendationsCopy {
  return recommendationsCopyByLocale[locale];
}
