import type { components } from "@bokashi/contracts/openapi";
import type { Locale } from "@/lib/i18n";

export type BadgeId = components["schemas"]["BadgeId"];

export interface ProgressCopy {
  ringLabel: (done: number, total: number) => string;
  ringCaption: string;
  streakTitle: string;
  streakDays: (n: number) => string;
  streakBest: (n: number) => string;
  checkinButton: string;
  checkinDone: string;
  checkinFailed: string;
  loadFailed: string;
  tickRow: (text: string) => string;
  toastClose: string;
  badges: Record<BadgeId, { title: string; text: string }>;
  badgeEarned: (title: string) => string;
}

export const progressCopyByLocale: Record<Locale, ProgressCopy> = {
  vi: {
    ringLabel: (done, total) => `Đã hoàn thành ${done} trên ${total} mục`,
    ringCaption: "Tiến độ của bạn",
    streakTitle: "Chuỗi chăm thùng",
    streakDays: (n) => `${n} ngày liên tiếp`,
    streakBest: (n) => `Dài nhất: ${n} ngày`,
    checkinButton: "Điểm danh hôm nay",
    checkinDone: "Đã điểm danh hôm nay",
    checkinFailed: "Không điểm danh được. Vui lòng thử lại.",
    loadFailed: "Không tải được tiến độ của bạn.",
    tickRow: (text) => `Đánh dấu đã làm: ${text}`,
    toastClose: "Đóng thông báo",
    badges: {
      bin_ready: { title: "Thùng sẵn sàng", text: "Bạn đã hoàn thành cả 3 bước thiết lập thùng." },
      week_streak: { title: "Chuỗi 7 ngày", text: "Bạn đã chăm thùng 7 ngày liên tiếp." },
      faq_explorer: { title: "Người khám phá", text: "Bạn đã xem hết 5 mục xử lý sự cố." },
      first_checkin: { title: "Điểm danh đầu tiên", text: "Lần đầu điểm danh chăm thùng." },
    },
    badgeEarned: (title) => `Huy hiệu mới: ${title}`,
  },
  en: {
    ringLabel: (done, total) => `${done} of ${total} items completed`,
    ringCaption: "Your progress",
    streakTitle: "Bin care streak",
    streakDays: (n) => `${n} days in a row`,
    streakBest: (n) => `Best: ${n} days`,
    checkinButton: "Check in today",
    checkinDone: "Checked in today",
    checkinFailed: "Could not check in. Please try again.",
    loadFailed: "Could not load your progress.",
    tickRow: (text) => `Mark as done: ${text}`,
    toastClose: "Dismiss notification",
    badges: {
      bin_ready: { title: "Bin ready", text: "You finished all 3 bin setup steps." },
      week_streak: { title: "7-day streak", text: "You looked after your bin 7 days in a row." },
      faq_explorer: { title: "Explorer", text: "You viewed all 5 troubleshooting topics." },
      first_checkin: { title: "First check-in", text: "Your first bin check-in." },
    },
    badgeEarned: (title) => `New badge: ${title}`,
  },
};

export function getProgressCopy(locale: Locale = "vi"): ProgressCopy {
  return progressCopyByLocale[locale];
}
