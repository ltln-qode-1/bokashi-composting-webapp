import type { Metadata } from "next";
import { RulesPage } from "@/components/admin/gamification";
import { gamification } from "@/content/gamification";

export const metadata: Metadata = { title: gamification.pageTitle };

export default function AdminGamificationPage() {
  return <RulesPage />;
}
