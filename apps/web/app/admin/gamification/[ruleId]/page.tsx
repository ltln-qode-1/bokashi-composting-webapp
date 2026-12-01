import type { Metadata } from "next";
import { RuleEditor } from "@/components/admin/gamification";
import { gamification } from "@/content/gamification";

export const metadata: Metadata = { title: gamification.pageTitle };

export default async function AdminRulePage({ params }: { params: Promise<{ ruleId: string }> }) {
  const { ruleId } = await params;
  return <RuleEditor ruleId={ruleId} />;
}
