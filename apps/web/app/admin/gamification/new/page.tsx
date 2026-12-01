import type { Metadata } from "next";
import { RuleEditor } from "@/components/admin/gamification";
import { gamification } from "@/content/gamification";

export const metadata: Metadata = { title: gamification.editor.newHeading };

export default function AdminNewRulePage() {
  return <RuleEditor />;
}
